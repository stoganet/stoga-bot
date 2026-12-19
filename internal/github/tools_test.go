package github

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	gh "github.com/google/go-github/v93/github"
	"go.mau.fi/util/exsync"

	"github.com/stoganet/stoga-bot/internal/agent"
)

type fakeGitHub struct {
	mu       sync.Mutex
	requests []string
	queries  []string
	refs     []string
	private  bool
	down     bool
}

func (f *fakeGitHub) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	if q := r.URL.Query().Get("q"); q != "" {
		f.queries = append(f.queries, q)
	}
	if ref := r.URL.Query().Get("ref"); ref != "" {
		f.refs = append(f.refs, ref)
	}
	private, down := f.private, f.down
	f.mu.Unlock()
	if down && r.URL.Path == "/search/code" {
		// Hijack and close the connection, so the client sees a network error.
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close() // The test only needs the connection gone.
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var body string
	switch r.URL.Path {
	case "/repos/stoganet/app":
		body = fmt.Sprintf(`{"name":"app","owner":{"login":"stoganet"},"default_branch":"main","private":%t}`, private)
	case "/repos/stoganet/app/branches/main":
		body = `{"commit":{"commit":{"tree":{"sha":"tree-app"}}}}`
	case "/repos/stoganet/rel":
		body = `{"name":"rel","owner":{"login":"stoganet"},"default_branch":"release/v2"}`
	case "/repos/stoganet/old-name":
		body = `{"name":"app","owner":{"login":"stoganet"},"default_branch":"main"}`
	case "/repos/stoganet/moved":
		body = `{"name":"moved","owner":{"login":"someone-else"},"default_branch":"main"}`
	case "/repos/stoganet/rel/branches/release/v2":
		body = `{"commit":{"commit":{"tree":{"sha":"tree-rel"}}}}`
	case "/repos/stoganet/rel/git/trees/tree-rel":
		body = `{"tree":[{"path":"main.go","type":"blob"}]}`
	case "/repos/stoganet/app/contents/docs/100%.md":
		body = `{"type":"file","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte("all of it")) + `"}`
	case "/orgs/stoganet/repos":
		if r.URL.Query().Get("type") != "public" {
			w.WriteHeader(http.StatusBadRequest)
			body = `{"message":"want type=public"}`
			break
		}
		if r.URL.Query().Get("page") == "2" {
			body = `[{"name":"docs"}]`
			break
		}
		w.Header().Set("Link", `<`+"http://"+r.Host+r.URL.Path+`?type=public&page=2>; rel="next"`)
		body = `[{"name":"app","description":"The app"},{"name":"secret","private":true}]`
	case "/repos/stoganet/app/git/trees/tree-app":
		body = `{"truncated":false,"tree":[` +
			`{"path":"go.mod","type":"blob"},{"path":"internal","type":"tree"},{"path":"vendor/lib","type":"commit"},` +
			`{"path":"internal/agent/agent.go","type":"blob"},{"path":"internal/agentx.go","type":"blob"}]}`
	case "/repos/stoganet/secret":
		body = `{"name":"secret","owner":{"login":"stoganet"},"default_branch":"main","private":true}`
	case "/repos/stoganet/app/contents/link":
		body = `{"type":"symlink","target":"go.mod"}`
	case "/repos/stoganet/revoked":
		body = `{"name":"revoked","owner":{"login":"stoganet"},"default_branch":"main"}`
	case "/repos/stoganet/revoked/branches/main":
		w.WriteHeader(http.StatusUnauthorized)
		body = `{"message":"Bad credentials"}`
	case "/repos/stoganet/empty":
		body = `{"name":"empty","owner":{"login":"stoganet"},"default_branch":"main","size":0}`
	case "/repos/stoganet/gone":
		body = `{"name":"gone","owner":{"login":"stoganet"},"default_branch":"main","size":120}`
	case "/repos/stoganet/huge":
		body = `{"name":"huge","owner":{"login":"stoganet"},"default_branch":"main"}`
	case "/repos/stoganet/huge/branches/main":
		body = `{"commit":{"commit":{"tree":{"sha":"tree-huge"}}}}`
	case "/repos/stoganet/huge/git/trees/tree-huge":
		var entries []string
		for i := range 3000 {
			entries = append(entries, fmt.Sprintf(`{"path":"pkg/very/long/directory/name/file%04d.go","type":"blob"}`, i))
		}
		body = `{"truncated":true,"tree":[` + strings.Join(entries, ",") + `]}`
	case "/repos/stoganet/big/branches/main":
		body = `{"commit":{"commit":{"tree":{"sha":"tree-big"}}}}`
	case "/repos/stoganet/big/git/trees/tree-big":
		body = `{"truncated":true,"tree":[{"path":"a.go","type":"blob"}]}`
	case "/repos/stoganet/big":
		body = `{"name":"big","owner":{"login":"stoganet"},"default_branch":"main"}`
	case "/repos/stoganet/app/contents/go.mod":
		body = `{"type":"file","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte("module x\n")) + `"}`
	case "/repos/stoganet/app/contents/logo.png":
		body = `{"type":"file","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte("\x89PN\x00")) + `"}`
	case "/repos/stoganet/app/contents/nul.txt":
		body = `{"type":"file","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte("a\x00b")) + `"}`
	case "/repos/stoganet/app/contents/long.txt":
		body = `{"type":"file","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", maxFileBytes+10))) + `"}`
	case "/repos/stoganet/app/contents/long-utf8.txt":
		body = `{"type":"file","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", maxFileBytes-1)+"ä"+strings.Repeat("x", 10))) + `"}`
	case "/repos/stoganet/app/contents/big.bin":
		body = `{"type":"file","encoding":"none","size":2000000,"content":""}`
	case "/repos/stoganet/app/contents/internal":
		body = `[{"type":"dir","name":"agent"}]`
	case "/search/code":
		if strings.Contains(r.URL.Query().Get("q"), "nothing") {
			body = `{"total_count":0,"items":[]}`
			break
		}
		if strings.Contains(r.URL.Query().Get("q"), "slow") {
			body = `{"total_count":0,"incomplete_results":true,"items":[]}`
			break
		}
		if strings.Contains(r.URL.Query().Get("q"), "huge-match") {
			body = `{"total_count":1,"items":[{"path":"big.go","repository":{"full_name":"stoganet/app"},"text_matches":[{"fragment":"` + strings.Repeat("x", maxListBytes) + `"}]}]}`
			break
		}
		if strings.Contains(r.URL.Query().Get("q"), "wide") {
			var items []string
			for i := range 20 {
				items = append(items, fmt.Sprintf(`{"path":"f%02d.go","repository":{"full_name":"stoganet/app"},"text_matches":[{"fragment":"%s"}]}`, i, strings.Repeat("x", 5000)))
			}
			body = `{"total_count":20,"items":[` + strings.Join(items, ",") + `]}`
			break
		}
		if strings.Contains(r.URL.Query().Get("q"), "fail") {
			w.WriteHeader(http.StatusUnprocessableEntity)
			body = `{"message":"Validation Failed","errors":[{"message":"bad query"}]}`
			break
		}
		if strings.Contains(r.URL.Query().Get("q"), "mixed") {
			body = `{"total_count":400,"items":[{"path":"a.go","repository":{"full_name":"stoganet/app"}},{"path":"b.go","repository":{"full_name":"stoganet/secret"}}]}`
			break
		}
		if strings.Contains(r.URL.Query().Get("q"), "only-here") {
			body = `{"total_count":30,"items":[{"path":"a.go","repository":{"full_name":"stoganet/app"}}]}`
			break
		}
		if strings.Contains(r.URL.Query().Get("q"), "elsewhere") {
			body = `{"total_count":5,"items":[{"path":"x.go","repository":{"full_name":"stoganet/secret"}}]}`
			break
		}
		body = `{"total_count":30,"items":[` +
			`{"path":"internal/agent/agent.go","repository":{"full_name":"stoganet/app"},"text_matches":[{"fragment":"func New(\n\tmodel Model"}]},` +
			`{"path":"leak.go","repository":{"full_name":"stoganet/secret"},"text_matches":[{"fragment":"secret"}]}]}`
	default:
		w.WriteHeader(http.StatusNotFound)
		body = `{"message":"Not Found"}`
	}
	_, _ = w.Write([]byte(body)) // A failed write only fails the test request.
}

func newTestClient(t *testing.T) (*Client, *fakeGitHub) {
	t.Helper()
	f := &fakeGitHub{}
	srv := httptest.NewTestServer(t, http.HandlerFunc(f.handler))
	httpClient := srv.Client() // Sets srv.URL.
	url := srv.URL + "/"
	api, err := gh.NewClient(gh.WithURLs(&url, &url), gh.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}
	return &Client{api: api, owner: owner, mu: exsync.NewChanMutex()}, f
}

func toolByName(t *testing.T, c *Client, name string) agent.Tool {
	t.Helper()
	for _, tl := range allTools(c) {
		if tl.Name() == name {
			return tl
		}
	}
	t.Fatalf("no tool %s", name)
	return nil
}

func TestToolSchemas(t *testing.T) {
	t.Parallel()
	c, _ := newTestClient(t)
	for _, tl := range allTools(c) {
		var schema struct {
			Type       string                     `json:"type"`
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if err := json.Unmarshal(tl.Schema(), &schema); err != nil {
			t.Errorf("%s schema: %v", tl.Name(), err)
			continue
		}
		if schema.Type != "object" {
			t.Errorf("%s schema = %s, want an object", tl.Name(), tl.Schema())
		}
		if tl.Name() != "list_repos" && (schema.Properties["repo"] == nil || len(schema.Required) == 0 || schema.Required[0] != "repo") {
			t.Errorf("%s schema = %s, want an object that requires repo", tl.Name(), tl.Schema())
		}
		if tl.Description() == "" {
			t.Errorf("%s has no description", tl.Name())
		}
	}
}

func allTools(c *Client) []agent.Tool {
	return append(c.ReadTools(), c.WriteTools()...)
}

func toolNames(tools []agent.Tool) []string {
	names := make([]string, len(tools))
	for i, tl := range tools {
		names[i] = tl.Name()
	}
	return names
}

func TestToolsSplitIntoReadAndWrite(t *testing.T) {
	t.Parallel()
	c, _ := newTestClient(t)
	wantRead := []string{"list_repos", "list_files", "read_file", "search_code", "list_pull_requests", "get_pull_request"}
	wantWrite := []string{"open_pull_request", "update_pull_request"}
	if got := toolNames(c.ReadTools()); !slices.Equal(got, wantRead) {
		t.Errorf("ReadTools() = %v, want %v", got, wantRead)
	}
	if got := toolNames(c.WriteTools()); !slices.Equal(got, wantWrite) {
		t.Errorf("WriteTools() = %v, want %v", got, wantWrite)
	}
}

func TestOnlyWriteToolsCarryWriteRules(t *testing.T) {
	t.Parallel()
	c, _ := newTestClient(t)
	for _, tl := range c.ReadTools() {
		if strings.Contains(tl.Description(), writeRules) {
			t.Errorf("read tool %s carries the write rules", tl.Name())
		}
	}
	for _, tl := range c.WriteTools() {
		if !strings.Contains(tl.Description(), writeRules) {
			t.Errorf("write tool %s lacks the write rules", tl.Name())
		}
	}
}

func TestTools(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		tool    string
		input   string
		want    string
		wantErr string
	}{
		{name: "list all files", tool: "list_files", input: `{"repo":"app"}`, want: `{"files":["go.mod","internal/agent/agent.go","internal/agentx.go"]}`},
		{name: "list a directory", tool: "list_files", input: `{"repo":"app","path":"internal/agent/"}`, want: `{"files":["internal/agent/agent.go"]}`},
		{name: "list repos", tool: "list_repos", input: `{}`, want: `{"repositories":[{"name":"app","description":"The app"},{"name":"docs"}]}`},
		{name: "list files on a branch with a slash", tool: "list_files", input: `{"repo":"rel"}`, want: `{"files":["main.go"]}`},
		{name: "read a file with a percent sign", tool: "read_file", input: `{"repo":"app","path":"docs/100%.md"}`, want: "all of it"},
		{name: "list a cut tree", tool: "list_files", input: `{"repo":"big"}`, want: `{"files":["a.go"],"truncated":true,"note":"GitHub cut the list short; use search_code to find other files"}`},
		{name: "list a missing directory", tool: "list_files", input: `{"repo":"app","path":"internal/agnet"}`, want: `{"files":[],"note":"no files under \"internal/agnet\""}`},
		{name: "list a submodule", tool: "list_files", input: `{"repo":"app","path":"vendor/lib"}`, want: `{"files":[],"note":"vendor/lib is a submodule, another repository"}`},
		{name: "list a file", tool: "list_files", input: `{"repo":"app","path":"go.mod"}`, want: `{"files":[],"note":"go.mod is a file; use read_file"}`},
		{name: "list a directory missing from a cut tree", tool: "list_files", input: `{"repo":"big","path":"web"}`, want: `{"files":[],"truncated":true,"note":"GitHub cut the list short; use search_code to find other files"}`},
		{name: "read a symlink", tool: "read_file", input: `{"repo":"app","path":"link"}`, want: "link is a symlink, not a file"},
		{name: "list a private repo", tool: "list_files", input: `{"repo":"secret"}`, wantErr: "repository not found"},
		{name: "read a private repo", tool: "read_file", input: `{"repo":"secret","path":"go.mod"}`, wantErr: "repository not found"},
		{name: "search a private repo", tool: "search_code", input: `{"repo":"secret","query":"x"}`, wantErr: "repository not found"},
		{name: "search code that looks like a qualifier", tool: "search_code", input: `{"repo":"app","query":"user: string"}`, want: `{"matches":[{"path":"internal/agent/agent.go","fragments":["func New(\n\tmodel Model"]}],"note":"some matches were outside this repository, so the total is not shown; narrow the query"}`},
		{name: "read a binary file", tool: "read_file", input: `{"repo":"app","path":"logo.png"}`, want: "logo.png is a binary file of 4 bytes"},
		{name: "read a file with a NUL byte", tool: "read_file", input: `{"repo":"app","path":"nul.txt"}`, want: "nul.txt is a binary file of 3 bytes"},
		{name: "read a too large file", tool: "read_file", input: `{"repo":"app","path":"big.bin"}`, wantErr: "too large"},
		{name: "list a missing repo", tool: "list_files", input: `{"repo":"missing"}`, wantErr: "repository not found"},
		{name: "list an empty repo", tool: "list_files", input: `{"repo":"empty"}`, want: `{"files":[],"note":"the repository has no commits"}`},
		{name: "list a repo whose branch vanished", tool: "list_files", input: `{"repo":"gone"}`, wantErr: "repository not found"},
		{name: "list a renamed repo", tool: "list_files", input: `{"repo":"old-name"}`, want: `{"files":["go.mod","internal/agent/agent.go","internal/agentx.go"]}`},
		{name: "read a repo moved to another owner", tool: "read_file", input: `{"repo":"moved","path":"go.mod"}`, wantErr: "repository not found"},
		{name: "read a file", tool: "read_file", input: `{"repo":"app","path":"go.mod"}`, want: "module x\n"},
		{name: "read a directory", tool: "read_file", input: `{"repo":"app","path":"internal"}`, wantErr: "use list_files"},
		{name: "read without path", tool: "read_file", input: `{"repo":"app"}`, wantErr: "path is required"},
		{name: "read a missing file", tool: "read_file", input: `{"repo":"app","path":"nope.go"}`, wantErr: "404"},
		{
			name:  "search",
			tool:  "search_code",
			input: `{"repo":"app","query":"func New"}`,
			want:  `{"matches":[{"path":"internal/agent/agent.go","fragments":["func New(\n\tmodel Model"]}],"note":"some matches were outside this repository, so the total is not shown; narrow the query"}`,
		},
		{name: "search keeps GitHub's count when nothing was filtered", tool: "search_code", input: `{"repo":"app","query":"only-here"}`, want: `{"matches":[{"path":"a.go"}],"total_count":30}`},
		{name: "search uses a quoted OR", tool: "search_code", input: `{"repo":"app","query":"\"a OR b\""}`, want: `{"matches":[{"path":"internal/agent/agent.go","fragments":["func New(\n\tmodel Model"]}],"note":"some matches were outside this repository, so the total is not shown; narrow the query"}`},
		{name: "search with matches in other repos", tool: "search_code", input: `{"repo":"app","query":"mixed"}`, want: `{"matches":[{"path":"a.go"}],"note":"some matches were outside this repository, so the total is not shown; narrow the query"}`},
		{name: "search finds nothing", tool: "search_code", input: `{"repo":"app","query":"nothing"}`, want: `{"matches":[],"total_count":0}`},
		{name: "search match too large to show", tool: "search_code", input: `{"repo":"app","query":"huge-match"}`, want: `{"matches":[],"total_count":1,"truncated":true}`},
		{name: "search times out", tool: "search_code", input: `{"repo":"app","query":"slow"}`, want: `{"matches":[],"total_count":0,"incomplete_results":true}`},
		{name: "search finds matches only elsewhere", tool: "search_code", input: `{"repo":"app","query":"elsewhere"}`, want: `{"matches":[],"note":"none of the matches on GitHub's first page were in this repository; narrow the query"}`},
		{name: "read a long file", tool: "read_file", input: `{"repo":"app","path":"long.txt"}`, want: strings.Repeat("x", maxFileBytes) + fmt.Sprintf("\n[file cut at %d of %d bytes; use search_code to find the part you need]\n", maxFileBytes, maxFileBytes+10)},
		{name: "cut inside a character", tool: "read_file", input: `{"repo":"app","path":"long-utf8.txt"}`, want: strings.Repeat("x", maxFileBytes-1) + fmt.Sprintf("\n[file cut at %d of %d bytes; use search_code to find the part you need]\n", maxFileBytes-1, maxFileBytes+11)},
		{name: "search without query", tool: "search_code", input: `{"repo":"app","query":"  "}`, wantErr: "query is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t)

			got, err := toolByName(t, c, tt.tool).Run(t.Context(), json.RawMessage(tt.input))

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Run() = %q, %v; want an error containing %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("Run() = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestSearchStaysInOwner(t *testing.T) {
	t.Parallel()
	c, f := newTestClient(t)

	if _, err := toolByName(t, c, "search_code").Run(t.Context(), json.RawMessage(`{"repo":"app","query":"func New"}`)); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if len(f.queries) != 1 || f.queries[0] != "repo:stoganet/app func New" {
		t.Errorf("search queries = %q, want the query limited to stoganet/app", f.queries)
	}
}

func TestToolsRejectInputBeforeCallingGitHub(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		tool  string
		input string
	}{
		{name: "other owner's repo", tool: "read_file", input: `{"repo":"other/app","path":"go.mod"}`},
		{name: "parent directory as repo", tool: "list_files", input: `{"repo":".."}`},
		{name: "path in repo", tool: "list_files", input: `{"repo":"../app"}`},
		{name: "empty repo", tool: "list_files", input: `{"repo":""}`},
		{name: "not json", tool: "list_files", input: `not json`},
		{name: "path leaves the repository", tool: "read_file", input: `{"repo":"app","path":"../../../../orgs/stoganet/members"}`},
		{name: "path reaches another owner", tool: "read_file", input: `{"repo":"app","path":"../../../other/app/contents/go.mod"}`},
		{name: "branch with a query", tool: "read_file", input: `{"repo":"app","path":"go.mod","branch":"main&ref=other"}`},
		{name: "encoded parent directory", tool: "read_file", input: `{"repo":"app","path":"%2e%2e/%2e%2e/x"}`},
		{name: "empty path segment", tool: "read_file", input: `{"repo":"app","path":"a//b"}`},
		{name: "path too long", tool: "read_file", input: `{"repo":"app","path":"` + strings.Repeat("a", 4097) + `"}`},
		{name: "parent directory in list path", tool: "list_files", input: `{"repo":"app","path":"../other"}`},
		{name: "qualifier in parentheses", tool: "search_code", input: `{"repo":"app","query":"token (repo:someone/x)"}`},
		{name: "qualifier in quotes", tool: "search_code", input: `{"repo":"app","query":"\"repo:someone/x\""}`},
		{name: "repo qualifier", tool: "search_code", input: `{"repo":"app","query":"x repo:other/app"}`},
		{name: "org qualifier", tool: "search_code", input: `{"repo":"app","query":"ORG:other x"}`},
		{name: "user qualifier", tool: "search_code", input: `{"repo":"app","query":"user:someone x"}`},
		{name: "negated qualifier", tool: "search_code", input: `{"repo":"app","query":"x -repo:stoganet/app"}`},
		{name: "OR", tool: "search_code", input: `{"repo":"app","query":"uniqueword OR secretproject"}`},
		{name: "OR in parentheses", tool: "search_code", input: `{"repo":"app","query":"(a)OR(b)"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, f := newTestClient(t)

			if _, err := toolByName(t, c, tt.tool).Run(t.Context(), json.RawMessage(tt.input)); err == nil {
				t.Fatal("Run() error = nil, want an error")
			}

			if len(f.requests) != 0 {
				t.Errorf("requests = %q, want none", f.requests)
			}
		})
	}
}

func TestToolsHideToken(t *testing.T) {
	t.Parallel()
	// The repository lookup succeeds, so every tool reaches its own request, which fails with the token in the body.
	srv, _ := newAppServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/repos/stoganet/app" {
			_, _ = w.Write([]byte(`{"name":"app","owner":{"login":"stoganet"},"default_branch":"main"}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"` + ghToken + `"}`)) // A failed write only fails the test request.
	})
	c, err := New(appID, testKey(t), owner, srv.URL, nil)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	inputs := map[string]string{
		"list_repos":         `{}`,
		"list_files":         `{"repo":"app"}`,
		"read_file":          `{"repo":"app","path":"go.mod"}`,
		"search_code":        `{"repo":"app","query":"x"}`,
		"list_pull_requests": `{"repo":"app"}`,
		"get_pull_request":   `{"repo":"app","number":1}`,
		"update_pull_request": `{"repo":"app","number":1,"message":"fix: x",` +
			`"files":[{"path":"a.go","content":"package a\n"}]}`,
		"open_pull_request": `{"repo":"app","branch":"fix-x","title":"fix: x","body":"Fixes x.",` +
			`"files":[{"path":"a.go","content":"package a\n"}]}`,
	}
	for _, tl := range allTools(c) {
		out, err := tl.Run(t.Context(), json.RawMessage(inputs[tl.Name()]))
		// Only a request sent with the installation token reaches the handler and gets the 500.
		if err == nil || !strings.Contains(err.Error(), "GitHub answered 500") {
			t.Fatalf("%s Run() error = %v, want the server's 500", tl.Name(), err)
		}
		for _, secret := range []string{ghToken, "PRIVATE KEY", "Bearer "} {
			if strings.Contains(out, secret) || strings.Contains(err.Error(), secret) {
				t.Errorf("%s output or error contains %q: %q, %v", tl.Name(), secret, out, err)
			}
		}
	}
}

func TestRepoMadePrivateIsRefused(t *testing.T) {
	t.Parallel()
	c, f := newTestClient(t)
	read := toolByName(t, c, "read_file")
	input := json.RawMessage(`{"repo":"app","path":"go.mod"}`)
	if _, err := read.Run(t.Context(), input); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	f.mu.Lock()
	f.private = true
	f.mu.Unlock()
	_, err := read.Run(t.Context(), input)

	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("Run() after the repo was made private error = %v, want it refused", err)
	}
}

func TestReadFileReadsBranch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "default branch", input: `{"repo":"app","path":"go.mod"}`, want: "main"},
		{name: "given branch", input: `{"repo":"app","path":"go.mod","branch":"stoga-bot/fix-x"}`, want: "stoga-bot/fix-x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, f := newTestClient(t)

			if _, err := toolByName(t, c, "read_file").Run(t.Context(), json.RawMessage(tt.input)); err != nil {
				t.Fatalf("Run() error = %v", err)
			}

			if len(f.refs) != 1 || f.refs[0] != tt.want {
				t.Errorf("refs = %q, want %q", f.refs, tt.want)
			}
		})
	}
}

func TestListFilesStopsBeforeOutputCap(t *testing.T) {
	t.Parallel()
	c, _ := newTestClient(t)

	got, err := toolByName(t, c, "list_files").Run(t.Context(), json.RawMessage(`{"repo":"huge"}`))
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	var out listFilesOutput
	if err := json.Unmarshal([]byte(got), &out); err != nil {
		t.Fatalf("output %q: %v", got[:min(len(got), 100)], err)
	}
	if len(got) > maxListBytes+200 || !out.Truncated || len(out.Files) == 0 || out.Note == "" {
		t.Errorf("Run() = %d bytes, %d files, truncated %v, note %q; want at most about %d bytes, cut with a note", len(got), len(out.Files), out.Truncated, out.Note, maxListBytes)
	}
}

func TestPrivateAndMissingReposLookTheSame(t *testing.T) {
	t.Parallel()
	c, _ := newTestClient(t)
	read := toolByName(t, c, "read_file")

	_, errPrivate := read.Run(t.Context(), json.RawMessage(`{"repo":"secret","path":"go.mod"}`))
	_, errMissing := read.Run(t.Context(), json.RawMessage(`{"repo":"missing","path":"go.mod"}`))

	if errPrivate == nil || errMissing == nil {
		t.Fatalf("errors = %v, %v; want both refused", errPrivate, errMissing)
	}
	if got, want := errPrivate.Error(), strings.ReplaceAll(errMissing.Error(), "missing", "secret"); got != want {
		t.Errorf("private repo error = %q, want it to read like a missing one: %q", got, want)
	}
}

func TestInvalidInputIsNotQuoted(t *testing.T) {
	t.Parallel()
	c, _ := newTestClient(t)

	_, err := toolByName(t, c, "read_file").Run(t.Context(), json.RawMessage(`{"repo":"app","path":["SECRET-INPUT"]}`))

	if want := "invalid input: want a JSON object with only the fields of the tool's schema"; err == nil || err.Error() != want {
		t.Errorf("Run() error = %v, want %q, which quotes nothing of the input", err, want)
	}
}

func TestSearchStopsBeforeOutputCap(t *testing.T) {
	t.Parallel()
	c, _ := newTestClient(t)

	got, err := toolByName(t, c, "search_code").Run(t.Context(), json.RawMessage(`{"repo":"app","query":"wide"}`))
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	var out searchOutput
	if err := json.Unmarshal([]byte(got), &out); err != nil {
		t.Fatalf("output %q: %v", got[:min(len(got), 100)], err)
	}
	if len(got) > maxListBytes+200 || !out.Truncated || len(out.Matches) == 0 || out.TotalCount == nil || *out.TotalCount != 20 {
		t.Errorf("Run() = %d bytes, %d matches, truncated %v; want at most about %d bytes and cut", len(got), len(out.Matches), out.Truncated, maxListBytes)
	}
}

func TestToolsRejectUnknownFields(t *testing.T) {
	t.Parallel()
	c, f := newTestClient(t)
	inputs := map[string]string{
		"list_repos":         `{"owner":"someone"}`,
		"list_files":         `{"repo":"app","owner":"someone"}`,
		"read_file":          `{"repo":"app","path":"go.mod","ref":"other"}`,
		"search_code":        `{"repo":"app","query":"x","org":"someone"}`,
		"list_pull_requests": `{"repo":"app","author":"someone"}`,
		"get_pull_request":   `{"repo":"app","number":1,"ref":"x"}`,
		"update_pull_request": `{"repo":"app","number":1,"message":"fix: x",` +
			`"files":[{"path":"a.go","content":"x"}],"force":true}`,
		"open_pull_request": `{"repo":"app","branch":"fix-x","title":"fix: x","body":"Fixes x.",` +
			`"files":[{"path":"a.go","content":"x"}],"base":"main"}`,
	}
	for _, tl := range allTools(c) {
		if _, err := tl.Run(t.Context(), json.RawMessage(inputs[tl.Name()])); err == nil {
			t.Errorf("%s Run() with an unknown field error = nil, want an error", tl.Name())
		}
		var schema struct {
			AdditionalProperties *bool `json:"additionalProperties"`
		}
		if err := json.Unmarshal(tl.Schema(), &schema); err != nil || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
			t.Errorf("%s schema = %s, want additionalProperties false", tl.Name(), tl.Schema())
		}
	}
	if len(f.requests) != 0 {
		t.Errorf("requests = %q, want none", f.requests)
	}
}

func TestToolErrorsDoNotQuoteInput(t *testing.T) {
	t.Parallel()
	const marker = "USER-TEXT"
	tests := []struct {
		name  string
		tool  string
		input string
		down  bool
	}{
		{name: "GitHub refuses the search", tool: "search_code", input: `{"repo":"app","query":"fail ` + marker + `"}`},
		{name: "GitHub cannot be reached", tool: "search_code", input: `{"repo":"app","query":"` + marker + `"}`, down: true},
		{name: "missing file", tool: "read_file", input: `{"repo":"app","path":"` + marker + `.go"}`},
		{name: "path leaves the repo", tool: "read_file", input: `{"repo":"app","path":"../` + marker + `"}`},
		{name: "bad repo name", tool: "list_files", input: `{"repo":"` + marker + `/x"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, f := newTestClient(t)
			if tt.down {
				f.mu.Lock()
				f.down = true
				f.mu.Unlock()
			}

			_, err := toolByName(t, c, tt.tool).Run(t.Context(), json.RawMessage(tt.input))

			if err == nil || strings.Contains(err.Error(), marker) {
				t.Errorf("Run() error = %v, want an error that does not quote the input", err)
			}
		})
	}
}

func TestListFilesForgetsTokenRefusedOnBranch(t *testing.T) {
	t.Parallel()
	c, _ := newTestClient(t)

	if _, err := toolByName(t, c, "list_files").Run(t.Context(), json.RawMessage(`{"repo":"revoked"}`)); err == nil {
		t.Fatal("Run() error = nil, want the 401")
	}

	c.mu.LockNoCtx()
	forgot := c.api == nil
	c.mu.Unlock()
	if !forgot {
		t.Error("client still cached after the branch lookup was refused with 401")
	}
}
