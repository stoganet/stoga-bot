package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v93/github"
	"go.mau.fi/util/exsync"
)

const (
	lookupTimeout = 30 * time.Second
	forgetTimeout = 5 * time.Second
)

// Client reads the public repositories of one GitHub owner, and opens pull requests in them, as a GitHub App
// installation.
type Client struct {
	owner   string
	baseURL string
	app     *ghinstallation.AppsTransport
	// trustedBots are the bot logins, besides the App's own, whose text may reach the model.
	trustedBots []string

	// login is the App's own login, <slug>[bot], set by the first successful lookup. It is atomic because the
	// cached client can be dropped and looked up again while other calls read it.
	login atomic.Pointer[string]

	// mu stops waiting when the caller's ctx ends, because the first lookup may hang on GitHub.
	mu  exsync.ChanMutex
	api *gh.Client
}

// New checks the App's private key. The App and its installation on owner are looked up on first use, so GitHub
// being down does not stop the bot. baseURL is empty for github.com. trustedBots are other bots, such as a review
// bot, whose pull requests and reviews the model may read.
func New(appID int64, privateKey []byte, owner, baseURL string, trustedBots []string) (*Client, error) {
	app, err := ghinstallation.NewAppsTransport(http.DefaultTransport, appID, privateKey)
	if err != nil {
		return nil, fmt.Errorf("github app key: %w", err)
	}
	if baseURL != "" {
		app.BaseURL = baseURL
	}
	return &Client{owner: owner, baseURL: baseURL, app: app, trustedBots: trustedBots, mu: exsync.NewChanMutex()}, nil
}

// botLogin returns the login GitHub gives the App's bot user, or "" before the first successful lookup.
func (c *Client) botLogin() string {
	if p := c.login.Load(); p != nil {
		return *p
	}
	return ""
}

// client returns the installation's API client, looking the App and its installation up on the first successful call.
func (c *Client) client(ctx context.Context) (*gh.Client, error) {
	if !c.mu.Lock(ctx) {
		return nil, fmt.Errorf("wait for the github client: %w", ctx.Err())
	}
	defer c.mu.Unlock()
	if c.api != nil {
		return c.api, nil
	}
	appAPI, err := c.newAPI(c.app)
	if err != nil {
		return nil, err
	}
	// Other calls wait on mu meanwhile, so the lookups get a short deadline of their own.
	lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	self, _, err := appAPI.Apps.Get(lookupCtx, "")
	if err != nil {
		return nil, apiError("look up the github app", err)
	}
	if self.GetSlug() == "" {
		return nil, errors.New("look up the github app: GitHub gave no slug")
	}
	inst, _, err := appAPI.Apps.GetOrganizationInstallation(lookupCtx, c.owner)
	if err != nil {
		return nil, apiError("find the github app installation", err)
	}
	app := *c.app
	itr := ghinstallation.NewFromAppsTransport(&app, inst.GetID())
	if c.baseURL != "" {
		itr.BaseURL = c.baseURL
	}
	api, err := c.newAPI(itr)
	if err != nil {
		return nil, err
	}
	c.login.Store(new(self.GetSlug() + "[bot]"))
	c.api = api
	return api, nil
}

// repoRef is a public repository of the Client's owner, under its current name.
type repoRef struct {
	api    *gh.Client
	name   string
	branch string
	empty  bool
}

// publicRepo looks name up on every call, so a repository made private stops being readable at once. Private,
// missing and moved repositories all give the same error, so the reply does not reveal which private ones exist.
func (c *Client) publicRepo(ctx context.Context, name string) (repoRef, error) {
	api, err := c.client(ctx)
	if err != nil {
		return repoRef{}, err
	}
	notFound := errors.New("repository not found")
	repo, _, err := api.Repositories.Get(ctx, c.owner, name)
	if errResp, ok := errors.AsType[*gh.ErrorResponse](err); ok && errResp.Response != nil && errResp.Response.StatusCode == http.StatusNotFound {
		return repoRef{}, notFound
	}
	if err != nil {
		c.forgetInstallation(ctx, api, err)
		return repoRef{}, apiError("get repository", err)
	}
	if repo.GetPrivate() || !strings.EqualFold(repo.GetOwner().GetLogin(), c.owner) {
		return repoRef{}, notFound
	}
	return repoRef{api: api, name: repo.GetName(), branch: repo.GetDefaultBranch(), empty: repo.GetSize() == 0}, nil
}

// forgetInstallation drops the cached client when GitHub refused the installation's token, for example after
// the App was reinstalled under a new installation ID, so the next call looks the installation up again.
// It also closes the response of a failed token request, which ghinstallation leaves open for the caller.
func (c *Client) forgetInstallation(ctx context.Context, failed *gh.Client, err error) {
	refused := false
	if tokenErr, ok := errors.AsType[*ghinstallation.HTTPError](err); ok && tokenErr.Response != nil {
		_ = tokenErr.Response.Body.Close() // Nothing is left to do if closing fails.
		switch tokenErr.Response.StatusCode {
		case http.StatusUnauthorized, http.StatusNotFound:
			refused = true
		}
	}
	if errResp, ok := errors.AsType[*gh.ErrorResponse](err); ok && errResp.Response != nil && errResp.Response.StatusCode == http.StatusUnauthorized {
		refused = true
	}
	if !refused {
		return
	}
	// The turn may be ending, but the stale client must still go so the lock may wait on a slow lookup.
	lockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), forgetTimeout)
	defer cancel()
	if !c.mu.Lock(lockCtx) {
		return
	}
	defer c.mu.Unlock()
	if c.api == failed {
		c.api = nil
	}
}

// apiError keeps only what kind of GitHub failure it was. Most go-github errors quote the request URL, which
// carries the model's input, and tool errors are logged, so any error not known to be safe loses its text.
func apiError(op string, err error) error {
	for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, ctxErr) {
			return fmt.Errorf("%s: %w", op, ctxErr)
		}
	}
	if _, ok := errors.AsType[*gh.RateLimitError](err); ok {
		return fmt.Errorf("%s: GitHub's rate limit was hit; try again later", op)
	}
	if _, ok := errors.AsType[*gh.AbuseRateLimitError](err); ok {
		return fmt.Errorf("%s: GitHub's rate limit was hit; try again later", op)
	}
	if tokenErr, ok := errors.AsType[*ghinstallation.HTTPError](err); ok && tokenErr.Response != nil {
		return fmt.Errorf("%s: GitHub refused the app's token: %s", op, tokenErr.Response.Status)
	}
	if errResp, ok := errors.AsType[*gh.ErrorResponse](err); ok && errResp.Response != nil {
		return fmt.Errorf("%s: GitHub answered %s", op, errResp.Response.Status)
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("%s: GitHub could not be reached", op)
	}
	return fmt.Errorf("%s: GitHub request failed", op)
}

func (c *Client) newAPI(transport http.RoundTripper) (*gh.Client, error) {
	opts := []gh.ClientOptionsFunc{gh.WithTransport(transport)}
	if c.baseURL != "" {
		opts = append(opts, gh.WithURLs(&c.baseURL, nil))
	}
	api, err := gh.NewClient(opts...)
	if err != nil {
		return nil, fmt.Errorf("github client: %w", err)
	}
	return api, nil
}
