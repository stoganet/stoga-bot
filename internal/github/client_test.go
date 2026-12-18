package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v93/github"
)

const (
	owner   = "stoganet"
	appID   = 7
	ghToken = "ghs_installation_secret"
	// appSlug differs from the bot's old hardcoded name, so a test shows the login comes from the lookup.
	appSlug = "stoga-bot-dev"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

// newAppServer acts as GitHub for the App login, then passes every other request to next.
// lookups counts the installation lookups.
func newAppServer(t *testing.T, next http.HandlerFunc) (srv *httptest.Server, lookups *atomic.Int32) {
	t.Helper()
	lookups = &atomic.Int32{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, `{"message":"no app jwt"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":7,"slug":"` + appSlug + `"}`)) // A failed write only fails the test request.
	})
	mux.HandleFunc("GET /orgs/"+owner+"/installation", func(w http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, `{"message":"no app jwt"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":42}`)) // As above.
	})
	mux.HandleFunc("POST /app/installations/42/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, `{"message":"no app jwt"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"` + ghToken + `","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`)) // As above.
	})
	mux.HandleFunc("/", next)
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, lookups
}

func TestClientUsesInstallationToken(t *testing.T) {
	t.Parallel()
	var auth string
	srv, lookups := newAppServer(t, func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"default_branch":"main"}`)) // A failed write only fails the test request.
	})
	c, err := New(appID, testKey(t), owner, srv.URL, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	api, err := c.client(t.Context())
	if err != nil {
		t.Fatalf("client() error = %v", err)
	}
	if _, _, err := api.Repositories.Get(t.Context(), owner, "x"); err != nil {
		t.Fatalf("Repositories.Get() error = %v", err)
	}

	if want := "token " + ghToken; auth != want {
		t.Errorf("Authorization = %q, want %q", auth, want)
	}
	if _, err := c.client(t.Context()); err != nil {
		t.Fatalf("second client() error = %v", err)
	}
	if n := lookups.Load(); n != 1 {
		t.Errorf("installation lookups = %d, want 1", n)
	}
	if got, want := c.botLogin(), appSlug+"[bot]"; got != want {
		t.Errorf("botLogin() = %q, want %q from the App's slug", got, want)
	}
}

func TestClientTrustsOwnLoginFromLookup(t *testing.T) {
	t.Parallel()
	srv, _ := newAppServer(t, http.NotFound)
	c, err := New(appID, testKey(t), owner, srv.URL, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if _, err := c.client(t.Context()); err != nil {
		t.Fatalf("client() error = %v", err)
	}

	own := &gh.User{Login: new(appSlug + "[bot]"), Type: new("Bot")}
	old := &gh.User{Login: new("stoga-bot[bot]"), Type: new("Bot")}
	if !c.trusted(own, "NONE") {
		t.Error("trusted(own login) = false, want true")
	}
	if c.trusted(old, "NONE") {
		t.Error("trusted(old hardcoded login) = true, want false")
	}
}

func TestNewRejectsInvalidKey(t *testing.T) {
	t.Parallel()
	if _, err := New(appID, []byte("not a key"), owner, "", nil); err == nil {
		t.Fatal("New() error = nil, want an error")
	}
}

func TestClientRetriesInstallationLookup(t *testing.T) {
	t.Parallel()
	srv, _ := newAppServer(t, http.NotFound)
	c, err := New(appID, testKey(t), "not-installed", srv.URL, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if _, err := c.client(t.Context()); err == nil || !strings.Contains(err.Error(), "installation") || strings.Contains(err.Error(), "/orgs/") {
		t.Fatalf("client() error = %v, want the failed installation lookup without its URL", err)
	}
	if got := c.botLogin(); got != "" {
		t.Errorf("botLogin() = %q after a failed connect, want it not cached", got)
	}
	c.owner = owner
	if _, err := c.client(t.Context()); err != nil {
		t.Errorf("client() after the owner is installed error = %v, want the failure not cached", err)
	}
}

func TestClientStopsWaitingWhenCtxEnds(t *testing.T) {
	t.Parallel()
	c, err := New(appID, testKey(t), owner, "", nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	c.mu.LockNoCtx()
	defer c.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := c.client(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("client() error = %v, want %v", err, context.Canceled)
	}
}

func TestClientForgetsRefusedInstallation(t *testing.T) {
	t.Parallel()
	var refuse atomic.Bool
	var tokens atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":7,"slug":"` + appSlug + `"}`)) // A failed write only fails the test request.
	})
	mux.HandleFunc("GET /orgs/"+owner+"/installation", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":42}`)) // As above.
	})
	mux.HandleFunc("POST /app/installations/42/access_tokens", func(w http.ResponseWriter, _ *http.Request) {
		if refuse.Load() {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		n := tokens.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		// Each token has already expired, so every request needs a new one.
		_, _ = fmt.Fprintf(w, `{"token":"t%d","expires_at":"%s"}`, n, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)) // As above.
	})
	mux.HandleFunc("GET /repos/"+owner+"/app", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"app","owner":{"login":"stoganet"},"default_branch":"main"}`)) // As above.
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := New(appID, testKey(t), owner, srv.URL, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if _, err := c.publicRepo(t.Context(), "app"); err != nil {
		t.Fatalf("publicRepo() error = %v", err)
	}

	refuse.Store(true)
	if _, err := c.publicRepo(t.Context(), "app"); err == nil {
		t.Fatal("publicRepo() with a refused token error = nil, want an error")
	}

	c.mu.LockNoCtx()
	forgotten := c.api == nil
	c.mu.Unlock()
	if !forgotten {
		t.Error("client still cached after GitHub refused the installation token")
	}
}

func TestClientForgetsRevokedToken(t *testing.T) {
	t.Parallel()
	srv, lookups := newAppServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`)) // A failed write only fails the test request.
	})
	c, err := New(appID, testKey(t), owner, srv.URL, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	for range 2 {
		if _, err := c.publicRepo(t.Context(), "app"); err == nil {
			t.Fatal("publicRepo() error = nil, want the 401")
		}
	}

	if n := lookups.Load(); n != 2 {
		t.Errorf("installation lookups = %d, want 2: the revoked client is dropped after the first 401", n)
	}
}

func TestForgetInstallationKeepsNewerClient(t *testing.T) {
	t.Parallel()
	c, err := New(appID, testKey(t), owner, "", nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	stale, err := c.newAPI(http.DefaultTransport)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := c.newAPI(http.DefaultTransport)
	if err != nil {
		t.Fatal(err)
	}
	c.api = fresh
	revoked := &gh.ErrorResponse{Response: &http.Response{StatusCode: http.StatusUnauthorized}}

	c.forgetInstallation(t.Context(), stale, revoked)
	if c.api != fresh {
		t.Fatal("a late 401 from an old client dropped the newer one")
	}
	c.forgetInstallation(t.Context(), fresh, revoked)
	if c.api != nil {
		t.Error("a 401 from the cached client did not drop it")
	}
}

func TestForgetInstallationOnlyOnRefusedToken(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		err        error
		wantForget bool
	}{
		{name: "token refused", err: &ghinstallation.HTTPError{Response: &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}}, wantForget: true},
		{name: "installation gone", err: &ghinstallation.HTTPError{Response: &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}}, wantForget: true},
		{name: "token rate limited", err: &ghinstallation.HTTPError{Response: &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}}},
		{name: "api refused a revoked token", err: &gh.ErrorResponse{Response: &http.Response{StatusCode: http.StatusUnauthorized}}, wantForget: true},
		{name: "api not found", err: &gh.ErrorResponse{Response: &http.Response{StatusCode: http.StatusNotFound}}},
		{name: "network error", err: errors.New("connection reset")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := New(appID, testKey(t), owner, "", nil)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			api, err := c.newAPI(http.DefaultTransport)
			if err != nil {
				t.Fatal(err)
			}
			c.api = api

			c.forgetInstallation(t.Context(), api, tt.err)

			if forgot := c.api == nil; forgot != tt.wantForget {
				t.Errorf("forgot = %v, want %v", forgot, tt.wantForget)
			}
		})
	}
}

func TestForgetInstallationAfterCtxEnded(t *testing.T) {
	t.Parallel()
	c, err := New(appID, testKey(t), owner, "", nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	api, err := c.newAPI(http.DefaultTransport)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// With the lock free and ctx ended, a lock that honours ctx would pick either way at random.
	for range 50 {
		c.api = api
		c.forgetInstallation(ctx, api, &gh.ErrorResponse{Response: &http.Response{StatusCode: http.StatusUnauthorized}})
		if c.api != nil {
			t.Fatal("client still cached after a 401 seen as the turn ended")
		}
	}
}

func TestAPIErrorDropsRequestURL(t *testing.T) {
	t.Parallel()
	const marker = "USER-TEXT"
	req := &http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "https", Host: "api.github.com", Path: "/search/code", RawQuery: "q=" + marker}}
	resp := &http.Response{Request: req, StatusCode: http.StatusForbidden, Status: "403 Forbidden"}
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "rate limit", err: &gh.RateLimitError{Response: resp, Message: "API rate limit exceeded"}, want: "search code: GitHub's rate limit was hit; try again later"},
		{name: "secondary rate limit", err: &gh.AbuseRateLimitError{Response: resp, Message: "secondary rate limit"}, want: "search code: GitHub's rate limit was hit; try again later"},
		{name: "error response", err: &gh.ErrorResponse{Response: resp, Message: marker}, want: "search code: GitHub answered 403 Forbidden"},
		{name: "redirect", err: &gh.RedirectionError{Response: resp, StatusCode: http.StatusMovedPermanently}, want: "search code: GitHub request failed"},
		{name: "network", err: &url.Error{Op: "Get", URL: req.URL.String(), Err: errors.New("connection reset")}, want: "search code: GitHub could not be reached"},
		{name: "unknown", err: fmt.Errorf("something about %s", marker), want: "search code: GitHub request failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(tt.err.Error(), marker) && tt.name != "redirect" {
				t.Fatalf("test error %q does not carry the marker", tt.err)
			}

			got := apiError("search code", tt.err)

			if got.Error() != tt.want {
				t.Errorf("apiError() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAPIErrorKeepsCtxErrors(t *testing.T) {
	t.Parallel()
	for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
		err := apiError("search code", &url.Error{Op: "Get", URL: "https://api.github.com/x?q=USER-TEXT", Err: ctxErr})
		if !errors.Is(err, ctxErr) || strings.Contains(err.Error(), "USER-TEXT") {
			t.Errorf("apiError() = %v, want %v without the URL", err, ctxErr)
		}
	}
}

func TestClientTrustsConfiguredBots(t *testing.T) {
	t.Parallel()
	rabbit := &gh.User{Login: new("coderabbitai[bot]"), Type: new("Bot")}
	tests := []struct {
		name        string
		trustedBots []string
		want        bool
	}{
		{name: "not configured", trustedBots: nil, want: false},
		{name: "configured", trustedBots: []string{"coderabbitai[bot]"}, want: true},
		{name: "configured in other case", trustedBots: []string{"CodeRabbitAI[bot]"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := New(appID, testKey(t), owner, "", tt.trustedBots)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			if got := c.trusted(rabbit, "NONE"); got != tt.want {
				t.Errorf("trusted(coderabbitai[bot]) = %v, want %v", got, tt.want)
			}
		})
	}
}
