package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	gh "github.com/google/go-github/v93/github"

	"github.com/stoganet/stoga-bot/internal/agent"
)

const (
	maxPullRequests  = 30
	maxPageItems     = 100
	maxPatchBytes    = 8 << 10
	maxTextBytes     = 4 << 10
	maxAllTextBytes  = 16 << 10
	maxAllPatchBytes = 24 << 10
)

var (
	trustedAssociations = []string{"OWNER", "MEMBER", "COLLABORATOR"}
	htmlComment         = regexp.MustCompile(`(?s)<!--.*?-->`)
)

type listPullRequestsInput struct {
	Repo  string `json:"repo"`
	State string `json:"state"`
}

type pullSummary struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Author string `json:"author"`
	Branch string `json:"branch"`
	State  string `json:"state"`
	Merged bool   `json:"merged,omitzero"`
	Draft  bool   `json:"draft,omitzero"`
}

type listPullRequestsOutput struct {
	PullRequests []pullSummary `json:"pull_requests"`
	Hidden       int           `json:"hidden_from_others,omitzero"`
	Truncated    bool          `json:"truncated,omitzero"`
}

type getPullRequestInput struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

type changedFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch,omitempty"`
}

type checkRun struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
}

type pullReview struct {
	Author string `json:"author"`
	State  string `json:"state"`
	Body   string `json:"body,omitempty"`
}

type pullComment struct {
	Author string `json:"author"`
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitzero"`
	Body   string `json:"body"`
}

type getPullRequestOutput struct {
	Number    int           `json:"number"`
	Title     string        `json:"title"`
	Body      string        `json:"body,omitempty"`
	Author    string        `json:"author"`
	State     string        `json:"state"`
	Merged    bool          `json:"merged,omitzero"`
	Draft     bool          `json:"draft,omitzero"`
	Branch    string        `json:"branch"`
	Base      string        `json:"base"`
	Mergeable *bool         `json:"mergeable,omitempty"`
	Hidden    int           `json:"comments_hidden_from_others,omitzero"`
	Truncated bool          `json:"truncated,omitzero"`
	Checks    []checkRun    `json:"checks"`
	Reviews   []pullReview  `json:"reviews"`
	Comments  []pullComment `json:"comments"`
	Files     []changedFile `json:"files"`
}

func (in *listPullRequestsInput) repo() string { return in.Repo }
func (in *getPullRequestInput) repo() string   { return in.Repo }

func (c *Client) listPullRequests(ctx context.Context, input json.RawMessage) (string, error) {
	var in listPullRequestsInput
	if err := decode(input, &in); err != nil {
		return "", err
	}
	if in.State == "" {
		in.State = "open"
	}
	if !slices.Contains([]string{"open", "closed", "all"}, in.State) {
		return "", errors.New("state must be open, closed or all")
	}
	repo, err := c.publicRepo(ctx, in.Repo)
	if err != nil {
		return "", err
	}
	opts := &gh.PullRequestListOptions{State: in.State, Sort: "updated", Direction: "desc"}
	opts.PerPage = maxPageItems
	pulls, resp, err := repo.api.PullRequests.List(ctx, c.owner, repo.name, opts)
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("list pull requests", err)
	}
	out := listPullRequestsOutput{PullRequests: []pullSummary{}, Truncated: resp != nil && resp.NextPage != 0}
	for _, p := range pulls {
		if !c.trusted(p.GetUser(), p.GetAuthorAssociation()) {
			out.Hidden++
			continue
		}
		if len(out.PullRequests) == maxPullRequests {
			out.Truncated = true
			continue
		}
		s := pullSummary{
			Number: p.GetNumber(), Title: p.GetTitle(), Author: p.GetUser().GetLogin(), Branch: p.GetHead().GetRef(),
			State: p.GetState(), Merged: p.MergedAt != nil, Draft: p.GetDraft(),
		}
		out.PullRequests = append(out.PullRequests, s)
	}
	return agent.EncodeOutput(out)
}

func (c *Client) getPullRequest(ctx context.Context, input json.RawMessage) (string, error) {
	var in getPullRequestInput
	if err := decode(input, &in); err != nil {
		return "", err
	}
	if in.Number <= 0 {
		return "", errors.New("number must be a pull request number")
	}
	repo, err := c.publicRepo(ctx, in.Repo)
	if err != nil {
		return "", err
	}
	api := repo.api
	p, _, err := api.PullRequests.Get(ctx, c.owner, repo.name, in.Number)
	if err != nil {
		c.forgetInstallation(ctx, api, err)
		return "", apiError("get pull request", err)
	}
	if !c.trusted(p.GetUser(), p.GetAuthorAssociation()) {
		return "", fmt.Errorf("pull request #%d was opened by someone outside Stoganet, so it is not shown", in.Number)
	}
	out := getPullRequestOutput{
		Number: p.GetNumber(), Title: p.GetTitle(), Body: cutText(p.GetBody(), maxTextBytes), Author: p.GetUser().GetLogin(),
		State: p.GetState(), Merged: p.GetMerged(), Draft: p.GetDraft(), Branch: p.GetHead().GetRef(), Base: p.GetBase().GetRef(),
		Mergeable: p.Mergeable,
		Checks:    []checkRun{}, Reviews: []pullReview{}, Comments: []pullComment{}, Files: []changedFile{},
	}
	page := &gh.ListOptions{PerPage: maxPageItems}
	textLeft, patchLeft := maxAllTextBytes-len(out.Body), maxAllPatchBytes

	runs, resp, err := api.Checks.ListCheckRunsForRef(ctx, c.owner, repo.name, p.GetHead().GetSHA(), &gh.ListCheckRunsOptions{ListOptions: *page})
	if err != nil {
		c.forgetInstallation(ctx, api, err)
		return "", apiError("list check runs", err)
	}
	out.Truncated = out.Truncated || resp.NextPage != 0
	for _, r := range runs.CheckRuns {
		cr := checkRun{Name: r.GetName(), Status: r.GetStatus(), Conclusion: r.GetConclusion()}
		out.Checks = append(out.Checks, cr)
	}

	reviews, resp, err := api.PullRequests.ListReviews(ctx, c.owner, repo.name, in.Number, page)
	if err != nil {
		c.forgetInstallation(ctx, api, err)
		return "", apiError("list reviews", err)
	}
	out.Truncated = out.Truncated || resp.NextPage != 0
	for _, r := range reviews {
		if !c.trusted(r.GetUser(), r.GetAuthorAssociation()) {
			out.Hidden++
			continue
		}
		rv := pullReview{Author: r.GetUser().GetLogin(), State: r.GetState(), Body: cutText(r.GetBody(), maxTextBytes)}
		// A review with no text only holds inline comments, which are listed below.
		if rv.Body == "" && rv.State == "COMMENTED" {
			continue
		}
		if !spend(&textLeft, len(rv.Body)) {
			out.Truncated = true
			continue
		}
		out.Reviews = append(out.Reviews, rv)
	}

	inline, resp, err := api.PullRequests.ListComments(ctx, c.owner, repo.name, in.Number, &gh.PullRequestListCommentsOptions{ListOptions: *page})
	if err != nil {
		c.forgetInstallation(ctx, api, err)
		return "", apiError("list review comments", err)
	}
	out.Truncated = out.Truncated || resp.NextPage != 0
	for _, cm := range inline {
		// A bot such as CodeRabbit answers whoever mentions it, so only its findings are kept, not its replies.
		if !c.trusted(cm.GetUser(), cm.GetAuthorAssociation()) || (isBot(cm.GetUser()) && cm.InReplyTo != nil) {
			out.Hidden++
			continue
		}
		pc := pullComment{Author: cm.GetUser().GetLogin(), Path: cm.GetPath(), Line: cm.GetLine(), Body: cutText(cm.GetBody(), maxTextBytes)}
		if !spend(&textLeft, len(pc.Body)) {
			out.Truncated = true
			continue
		}
		out.Comments = append(out.Comments, pc)
	}

	general, resp, err := api.Issues.ListComments(ctx, c.owner, repo.name, in.Number, &gh.IssueListCommentsOptions{ListOptions: *page})
	if err != nil {
		c.forgetInstallation(ctx, api, err)
		return "", apiError("list comments", err)
	}
	out.Truncated = out.Truncated || resp.NextPage != 0
	for _, cm := range general {
		// A bot's comment in the conversation may answer anyone who mentioned it.
		if !c.trusted(cm.GetUser(), cm.GetAuthorAssociation()) || isBot(cm.GetUser()) {
			out.Hidden++
			continue
		}
		pc := pullComment{Author: cm.GetUser().GetLogin(), Body: cutText(cm.GetBody(), maxTextBytes)}
		if !spend(&textLeft, len(pc.Body)) {
			out.Truncated = true
			continue
		}
		out.Comments = append(out.Comments, pc)
	}

	files, resp, err := api.PullRequests.ListFiles(ctx, c.owner, repo.name, in.Number, page)
	if err != nil {
		c.forgetInstallation(ctx, api, err)
		return "", apiError("list changed files", err)
	}
	out.Truncated = out.Truncated || resp.NextPage != 0
	for _, f := range files {
		cf := changedFile{Path: f.GetFilename(), Status: f.GetStatus(), Additions: f.GetAdditions(), Deletions: f.GetDeletions(), Patch: cut(f.GetPatch(), maxPatchBytes)}
		// The file is still listed without its patch, and read_file can show it.
		if !spend(&patchLeft, len(cf.Patch)) {
			cf.Patch = ""
			out.Truncated = true
		}
		out.Files = append(out.Files, cf)
	}
	return agent.EncodeOutput(out)
}

// trusted reports whether text by u, with the given relationship to the repository, may reach the model.
func (c *Client) trusted(u *gh.User, association string) bool {
	if isBot(u) {
		login := u.GetLogin()
		own := c.botLogin()
		return slices.ContainsFunc(c.trustedBots, func(b string) bool { return strings.EqualFold(b, login) }) ||
			(login != "" && strings.EqualFold(login, own))
	}
	return slices.Contains(trustedAssociations, association)
}

// spend takes n bytes from *left and reports whether they fit.
func spend(left *int, n int) bool {
	if n > *left {
		return false
	}
	*left -= n
	return true
}

// cutText drops HTML comments, which bots fill with hidden state, and cuts the text at n bytes.
func cutText(s string, n int) string {
	return cut(strings.TrimSpace(htmlComment.ReplaceAllString(s, "")), n)
}

// cut cuts s at n bytes without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "\n[cut]"
}

func isBot(u *gh.User) bool { return u.GetType() == "Bot" }
