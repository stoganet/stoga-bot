package github

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	gh "github.com/google/go-github/v93/github"
	"go.mau.fi/util/exsync"
)

const bot = `"user":{"login":"stoga-bot[bot]","type":"Bot"},`

// fakeRepo acts as GitHub for the repository stoganet/app, whose default branch main is at commit base-commit.
type fakeRepo struct {
	mu          sync.Mutex
	requests    []string
	bodies      map[string]string
	refExists   bool
	prFails     bool
	branchMoved bool
}

func (f *fakeRepo) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body) // A failed read leaves the body empty, which the test then reports.
	f.mu.Lock()
	key := r.Method + " " + r.URL.Path
	f.requests = append(f.requests, key)
	f.bodies[key] = string(b)
	refExists, prFails, branchMoved := f.refExists, f.prFails, f.branchMoved
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	status, body := http.StatusOK, ""
	switch key {
	case "GET /repos/stoganet/app":
		body = `{"name":"app","owner":{"login":"stoganet"},"default_branch":"main","size":10}`
	case "GET /repos/stoganet/secret":
		body = `{"name":"secret","owner":{"login":"stoganet"},"default_branch":"main","private":true}`
	case "GET /repos/stoganet/empty":
		body = `{"name":"empty","owner":{"login":"stoganet"},"default_branch":"main","size":0}`
	case "GET /repos/stoganet/app/branches/main":
		body = `{"commit":{"sha":"base-commit","commit":{"tree":{"sha":"base-tree"}}}}`
	case "GET /repos/stoganet/app/pulls/12":
		body = `{"number":12,"state":"open","html_url":"https://github.com/stoganet/app/pull/12",` + bot +
			`"head":{"ref":"stoga-bot/fix-x","sha":"head-commit","repo":{"full_name":"stoganet/app"}}}`
	case "GET /repos/stoganet/app/pulls/13":
		body = `{"number":13,"state":"open",` + bot + `"head":{"ref":"stoga-bot/fix-x","sha":"fork-commit","repo":{"full_name":"someone/app"}}}`
	case "GET /repos/stoganet/app/pulls/14":
		body = `{"number":14,"state":"open",` + bot + `"head":{"ref":"feat/x","sha":"other-commit","repo":{"full_name":"stoganet/app"}}}`
	case "GET /repos/stoganet/app/pulls/15":
		body = `{"number":15,"state":"closed",` + bot + `"head":{"ref":"stoga-bot/old","sha":"old-commit","repo":{"full_name":"stoganet/app"}}}`
	case "GET /repos/stoganet/app/pulls/16":
		body = `{"number":16,"state":"open","user":{"login":"maintainer","type":"User"},` +
			`"head":{"ref":"stoga-bot/fix-x","sha":"head-commit","repo":{"full_name":"stoganet/app"}}}`
	case "GET /repos/stoganet/app/pulls/17":
		body = `{"number":17,"state":"open","user":{"login":"stoga-bot[bot]","type":"User"},` +
			`"head":{"ref":"stoga-bot/fix-x","sha":"head-commit","repo":{"full_name":"stoganet/app"}}}`
	case "GET /repos/stoganet/app/pulls/18":
		body = `{"number":18,"state":"open","html_url":"https://github.com/stoganet/app/pull/18","user":{"login":"Stoga-Bot[bot]","type":"Bot"},` +
			`"head":{"ref":"stoga-bot/fix-x","sha":"head-commit","repo":{"full_name":"stoganet/app"}}}`
	case "GET /repos/stoganet/app/git/commits/head-commit":
		body = `{"sha":"head-commit","tree":{"sha":"base-tree"}}`
	case "PATCH /repos/stoganet/app/git/refs/heads/stoga-bot/fix-x":
		body = `{"ref":"refs/heads/stoga-bot/fix-x"}`
		if branchMoved {
			status, body = http.StatusUnprocessableEntity, `{"message":"Update is not a fast forward"}`
		}
	case "GET /repos/stoganet/app/git/trees/base-tree":
		body = `{"tree":[` +
			`{"path":"main.go","mode":"100644","type":"blob"},` +
			`{"path":"run.sh","mode":"100755","type":"blob"},` +
			`{"path":"link","mode":"120000","type":"blob"},` +
			`{"path":"vendor/lib","mode":"160000","type":"commit"},` +
			`{"path":"docs","mode":"040000","type":"tree"}]}`
	case "GET /repos/stoganet/huge":
		body = `{"name":"huge","owner":{"login":"stoganet"},"default_branch":"main","size":10}`
	case "GET /repos/stoganet/huge/branches/main":
		body = `{"commit":{"sha":"huge-commit","commit":{"tree":{"sha":"huge-tree"}}}}`
	case "GET /repos/stoganet/huge/git/trees/huge-tree":
		body = `{"truncated":true,"tree":[{"path":"main.go","mode":"100644","type":"blob"}]}`
	case "POST /repos/stoganet/app/git/trees":
		status, body = http.StatusCreated, `{"sha":"new-tree"}`
	case "POST /repos/stoganet/app/git/commits":
		status, body = http.StatusCreated, `{"sha":"new-commit"}`
	case "POST /repos/stoganet/app/git/refs":
		status, body = http.StatusCreated, `{"ref":"refs/heads/x"}`
		if refExists {
			status, body = http.StatusUnprocessableEntity, `{"message":"Reference already exists"}`
		}
	case "POST /repos/stoganet/app/pulls":
		status, body = http.StatusCreated, `{"number":12,"html_url":"https://github.com/stoganet/app/pull/12"}`
		if prFails {
			status, body = http.StatusUnprocessableEntity, `{"message":"Validation Failed"}`
		}
	default:
		status, body = http.StatusNotFound, `{"message":"Not Found"}`
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body)) // A failed write only fails the test request.
}

func (f *fakeRepo) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, r)
		}
	}
	return out
}

func newPullTestClient(t *testing.T) (*Client, *fakeRepo) {
	t.Helper()
	f := &fakeRepo{bodies: map[string]string{}}
	srv := httptest.NewTestServer(t, http.HandlerFunc(f.handler))
	httpClient := srv.Client() // Sets srv.URL.
	url := srv.URL + "/"
	api, err := gh.NewClient(gh.WithURLs(&url, &url), gh.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{api: api, owner: owner, mu: exsync.NewChanMutex()}
	c.login.Store(new("stoga-bot[bot]"))
	return c, f
}

func prInput(files string) string {
	return `{"repo":"app","branch":"fix-typing","title":"fix(matrix): stop typing on failure","body":"Stops typing.","files":` + files + `}`
}

func TestOpenPullRequest(t *testing.T) {
	t.Parallel()
	c, f := newPullTestClient(t)

	got, err := toolByName(t, c, "open_pull_request").Run(t.Context(),
		json.RawMessage(prInput(`[{"path":"main.go","content":"package main\n"},{"path":"/run.sh","content":"echo hi\n"},{"path":"new/dir/a.go","content":"package dir\n"}]`)))
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if want := `{"number":12,"url":"https://github.com/stoganet/app/pull/12","branch":"stoga-bot/fix-typing"}`; got != want {
		t.Errorf("Run() = %s, want %s", got, want)
	}
	wantWrites := []string{
		"POST /repos/stoganet/app/git/trees",
		"POST /repos/stoganet/app/git/commits",
		"POST /repos/stoganet/app/git/refs",
		"POST /repos/stoganet/app/pulls",
	}
	if w := f.writes(); !slices.Equal(w, wantWrites) {
		t.Errorf("writes = %q, want %q", w, wantWrites)
	}

	var tree struct {
		BaseTree string `json:"base_tree"`
		Tree     []struct {
			Path, Mode, Type, Content string
		} `json:"tree"`
	}
	if err := json.Unmarshal([]byte(f.bodies["POST /repos/stoganet/app/git/trees"]), &tree); err != nil {
		t.Fatal(err)
	}
	if tree.BaseTree != "base-tree" || len(tree.Tree) != 3 ||
		tree.Tree[0].Path != "main.go" || tree.Tree[0].Mode != modeFile || tree.Tree[0].Content != "package main\n" ||
		tree.Tree[1].Path != "run.sh" || tree.Tree[1].Mode != modeExecutable ||
		tree.Tree[2].Path != "new/dir/a.go" || tree.Tree[2].Mode != modeFile || tree.Tree[2].Type != "blob" {
		t.Errorf("tree = %+v, want the three files on base-tree with run.sh still executable", tree)
	}

	var commit struct {
		Message string   `json:"message"`
		Tree    string   `json:"tree"`
		Parents []string `json:"parents"`
	}
	if err := json.Unmarshal([]byte(f.bodies["POST /repos/stoganet/app/git/commits"]), &commit); err != nil {
		t.Fatal(err)
	}
	if commit.Message != "fix(matrix): stop typing on failure" || commit.Tree != "new-tree" || !slices.Equal(commit.Parents, []string{"base-commit"}) {
		t.Errorf("commit = %+v, want the title on new-tree with parent base-commit", commit)
	}

	var ref gh.CreateRef
	if err := json.Unmarshal([]byte(f.bodies["POST /repos/stoganet/app/git/refs"]), &ref); err != nil {
		t.Fatal(err)
	}
	if ref.Ref != "refs/heads/stoga-bot/fix-typing" || ref.SHA != "new-commit" {
		t.Errorf("ref = %+v, want refs/heads/stoga-bot/fix-typing at new-commit", ref)
	}

	var pr gh.CreatePullRequest
	if err := json.Unmarshal([]byte(f.bodies["POST /repos/stoganet/app/pulls"]), &pr); err != nil {
		t.Fatal(err)
	}
	if pr.Head != "stoga-bot/fix-typing" || pr.Base != "main" || pr.GetTitle() != "fix(matrix): stop typing on failure" || pr.GetBody() != "Stops typing." {
		t.Errorf("pull request = %+v, want stoga-bot/fix-typing into main", pr)
	}
}

func TestOpenPullRequestRejectsInputBeforeWriting(t *testing.T) {
	t.Parallel()
	file := `[{"path":"main.go","content":"x"}]`
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "branch with a slash", input: `{"repo":"app","branch":"x/main","title":"fix: x","body":"b","files":` + file + `}`, wantErr: "invalid branch"},
		{name: "full ref as branch", input: `{"repo":"app","branch":"refs/heads/main","title":"fix: x","body":"b","files":` + file + `}`, wantErr: "invalid branch"},
		{name: "parent directory as branch", input: `{"repo":"app","branch":"..","title":"fix: x","body":"b","files":` + file + `}`, wantErr: "invalid branch"},
		{name: "upper case branch", input: `{"repo":"app","branch":"Fix","title":"fix: x","body":"b","files":` + file + `}`, wantErr: "invalid branch"},
		{name: "empty branch", input: `{"repo":"app","branch":"","title":"fix: x","body":"b","files":` + file + `}`, wantErr: "invalid branch"},
		{name: "title not conventional", input: `{"repo":"app","branch":"x","title":"Fix x","body":"b","files":` + file + `}`, wantErr: "invalid title"},
		{name: "title on two lines", input: `{"repo":"app","branch":"x","title":"fix: x\nmore","body":"b","files":` + file + `}`, wantErr: "invalid title"},
		{name: "title too long", input: `{"repo":"app","branch":"x","title":"fix: ` + strings.Repeat("x", maxTitleBytes) + `","body":"b","files":` + file + `}`, wantErr: "invalid title"},
		{name: "empty body", input: `{"repo":"app","branch":"x","title":"fix: x","body":" ","files":` + file + `}`, wantErr: "body is required"},
		{name: "no files", input: prInput(`[]`), wantErr: "files is required"},
		{name: "too many files", input: prInput(`[` + strings.TrimSuffix(strings.Repeat(`{"path":"a.go","content":"x"},`, maxChangedFiles+1), ",") + `]`), wantErr: "at most"},
		{name: "path leaves the repository", input: prInput(`[{"path":"../x","content":"x"}]`), wantErr: "files[0]"},
		{name: "encoded parent directory", input: prInput(`[{"path":"%2e%2e/x","content":"x"}]`), wantErr: "files[0]"},
		{name: "empty path", input: prInput(`[{"path":"/","content":"x"}]`), wantErr: "has no path"},
		{name: "workflow file", input: prInput(`[{"path":".github/workflows/ci.yml","content":"x"}]`), wantErr: "workflows"},
		{name: "workflow file in other case", input: prInput(`[{"path":".GitHub/Workflows/ci.yml","content":"x"}]`), wantErr: "workflows"},
		{name: "same path twice", input: prInput(`[{"path":"a.go","content":"x"},{"path":"/a.go","content":"y"}]`), wantErr: "given twice"},
		{name: "NUL byte", input: prInput(`[{"path":"a.bin","content":"a\u0000b"}]`), wantErr: "only text"},
		{name: "too large", input: prInput(`[{"path":"a.txt","content":"` + strings.Repeat("x", maxChangeBytes+1) + `"}]`), wantErr: "larger than"},
		{name: "missing content", input: prInput(`[{"path":"main.go"}]`), wantErr: "has no content"},
		{name: "empty content", input: prInput(`[{"path":"main.go","content":""}]`), wantErr: "has no content"},
		{name: "null content", input: prInput(`[{"path":"main.go","content":null}]`), wantErr: "has no content"},
		{name: "unknown field in a file", input: prInput(`[{"path":"a.go","content":"x","mode":"120000"}]`), wantErr: "invalid input"},
		{name: "unknown base field", input: `{"repo":"app","branch":"x","title":"fix: x","body":"b","base":"other","files":` + file + `}`, wantErr: "invalid input"},
		{name: "private repo", input: `{"repo":"secret","branch":"x","title":"fix: x","body":"b","files":` + file + `}`, wantErr: "repository not found"},
		{name: "empty repo", input: `{"repo":"empty","branch":"x","title":"fix: x","body":"b","files":` + file + `}`, wantErr: "no commits"},
		{name: "symlink", input: prInput(`[{"path":"link","content":"x"}]`), wantErr: "not a regular file"},
		{name: "submodule", input: prInput(`[{"path":"vendor/lib","content":"x"}]`), wantErr: "not a regular file"},
		{name: "directory", input: prInput(`[{"path":"docs","content":"x"}]`), wantErr: "not a regular file"},
		{name: "inside a file", input: prInput(`[{"path":"main.go/x.go","content":"x"}]`), wantErr: "not a directory"},
		{name: "tree too large to check", input: `{"repo":"huge","branch":"x","title":"fix: x","body":"b","files":` + file + `}`, wantErr: "too large"},
		{name: "inside a submodule", input: prInput(`[{"path":"vendor/lib/x.go","content":"x"}]`), wantErr: "not a directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, f := newPullTestClient(t)

			_, err := toolByName(t, c, "open_pull_request").Run(t.Context(), json.RawMessage(tt.input))

			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Run() error = %v, want %q", err, tt.wantErr)
			}
			if w := f.writes(); len(w) != 0 {
				t.Errorf("writes = %q, want none", w)
			}
		})
	}
}

func TestOpenPullRequestNeverMovesExistingBranch(t *testing.T) {
	t.Parallel()
	c, f := newPullTestClient(t)
	f.refExists = true

	_, err := toolByName(t, c, "open_pull_request").Run(t.Context(), json.RawMessage(prInput(`[{"path":"main.go","content":"x"}]`)))

	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("Run() error = %v, want the branch to exist", err)
	}
	for _, w := range f.writes() {
		if strings.HasPrefix(w, "PATCH ") || strings.Contains(w, "/pulls") {
			t.Errorf("writes include %q, want no ref update and no pull request", w)
		}
	}
}

func TestOpenPullRequestReportsCreatedBranch(t *testing.T) {
	t.Parallel()
	c, f := newPullTestClient(t)
	f.prFails = true

	_, err := toolByName(t, c, "open_pull_request").Run(t.Context(), json.RawMessage(prInput(`[{"path":"main.go","content":"x"}]`)))

	if err == nil || !strings.Contains(err.Error(), "branch was created") || !strings.Contains(err.Error(), "GitHub answered 422") {
		t.Errorf("Run() error = %v, want the created branch and GitHub's 422", err)
	}
}

func TestOpenPullRequestErrorsDoNotQuoteInput(t *testing.T) {
	t.Parallel()
	const marker = "USER-TEXT"
	tests := []struct {
		name  string
		input string
	}{
		{name: "path leaves the repository", input: prInput(`[{"path":"../` + marker + `","content":"x"}]`)},
		{name: "workflow file", input: prInput(`[{"path":".github/workflows/` + marker + `","content":"x"}]`)},
		{name: "inside a symlink", input: prInput(`[{"path":"link/` + marker + `","content":"x"}]`)},
		{name: "bad branch", input: `{"repo":"app","branch":"` + marker + `","title":"fix: x","body":"b","files":[{"path":"a","content":"x"}]}`},
		{name: "bad title", input: `{"repo":"app","branch":"x","title":"` + marker + `","body":"b","files":[{"path":"a","content":"x"}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newPullTestClient(t)

			_, err := toolByName(t, c, "open_pull_request").Run(t.Context(), json.RawMessage(tt.input))

			if err == nil || strings.Contains(err.Error(), marker) {
				t.Errorf("Run() error = %v, want an error that does not quote the input", err)
			}
		})
	}
}

func updateInput(number int, files string) string {
	return fmt.Sprintf(`{"repo":"app","number":%d,"message":"fix(matrix): check the error","files":%s}`, number, files)
}

func TestUpdatePullRequest(t *testing.T) {
	t.Parallel()
	c, f := newPullTestClient(t)

	got, err := toolByName(t, c, "update_pull_request").Run(t.Context(), json.RawMessage(updateInput(12, `[{"path":"run.sh","content":"echo fixed\n"}]`)))
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if want := `{"number":12,"url":"https://github.com/stoganet/app/pull/12","commit":"new-commit"}`; got != want {
		t.Errorf("Run() = %s, want %s", got, want)
	}
	if want := []string{"POST /repos/stoganet/app/git/trees", "POST /repos/stoganet/app/git/commits", "PATCH /repos/stoganet/app/git/refs/heads/stoga-bot/fix-x"}; !slices.Equal(f.writes(), want) {
		t.Errorf("writes = %q, want %q", f.writes(), want)
	}
	var tree struct {
		BaseTree string           `json:"base_tree"`
		Tree     []map[string]any `json:"tree"`
	}
	if err := json.Unmarshal([]byte(f.bodies["POST /repos/stoganet/app/git/trees"]), &tree); err != nil {
		t.Fatal(err)
	}
	if tree.BaseTree != "base-tree" || len(tree.Tree) != 1 || tree.Tree[0]["mode"] != "100755" {
		t.Errorf("tree = %+v, want run.sh on the branch's tree, still executable", tree)
	}
	var commit struct {
		Message string   `json:"message"`
		Parents []string `json:"parents"`
	}
	if err := json.Unmarshal([]byte(f.bodies["POST /repos/stoganet/app/git/commits"]), &commit); err != nil {
		t.Fatal(err)
	}
	if commit.Message != "fix(matrix): check the error" || !slices.Equal(commit.Parents, []string{"head-commit"}) {
		t.Errorf("commit = %+v, want the message on top of the branch's head", commit)
	}
	// The body ends with the encoder's newline.
	if got, want := strings.TrimSpace(f.bodies["PATCH /repos/stoganet/app/git/refs/heads/stoga-bot/fix-x"]), `{"sha":"new-commit","force":false}`; got != want {
		t.Errorf("ref update = %s, want %s", got, want)
	}
}

func TestUpdatePullRequestOnlyChangesOwnOpenBranches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		number  int
		wantErr string
	}{
		{name: "branch of a fork with the same name", number: 13, wantErr: "is not from a stoga-bot/ branch"},
		{name: "branch without the prefix", number: 14, wantErr: "is not from a stoga-bot/ branch"},
		{name: "closed pull request", number: 15, wantErr: "is not open"},
		{name: "opened by a person", number: 16, wantErr: "not opened by the bot"},
		{name: "person named like the bot", number: 17, wantErr: "not opened by the bot"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, f := newPullTestClient(t)

			_, err := toolByName(t, c, "update_pull_request").Run(t.Context(), json.RawMessage(updateInput(tt.number, `[{"path":"main.go","content":"x"}]`)))

			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Run() error = %v, want %q", err, tt.wantErr)
			}
			if w := f.writes(); len(w) != 0 {
				t.Errorf("writes = %q, want none", w)
			}
		})
	}
}

func TestUpdatePullRequestRejectsInputBeforeCallingGitHub(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "no number", input: `{"repo":"app","number":0,"message":"fix: x","files":[{"path":"a.go","content":"x"}]}`, wantErr: "number"},
		{name: "message is not conventional", input: `{"repo":"app","number":12,"message":"fixed it","files":[{"path":"a.go","content":"x"}]}`, wantErr: "invalid message"},
		{name: "workflow file", input: updateInput(12, `[{"path":".github/workflows/ci.yml","content":"x"}]`), wantErr: ".github/workflows"},
		{name: "empty content", input: updateInput(12, `[{"path":"a.go","content":""}]`), wantErr: "has no content"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, f := newPullTestClient(t)

			_, err := toolByName(t, c, "update_pull_request").Run(t.Context(), json.RawMessage(tt.input))

			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Run() error = %v, want %q", err, tt.wantErr)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.requests) != 0 {
				t.Errorf("requests = %q, want none", f.requests)
			}
		})
	}
}

func TestUpdatePullRequestNeverOverwritesNewerCommits(t *testing.T) {
	t.Parallel()
	c, f := newPullTestClient(t)
	f.branchMoved = true

	_, err := toolByName(t, c, "update_pull_request").Run(t.Context(), json.RawMessage(updateInput(12, `[{"path":"main.go","content":"x"}]`)))

	if err == nil || !strings.Contains(err.Error(), "the branch changed") {
		t.Errorf("Run() error = %v, want the branch-changed error", err)
	}
}

func TestUpdatePullRequestMatchesBotLoginInAnyCase(t *testing.T) {
	t.Parallel()
	c, f := newPullTestClient(t)

	if _, err := toolByName(t, c, "update_pull_request").Run(t.Context(), json.RawMessage(updateInput(18, `[{"path":"main.go","content":"x"}]`))); err != nil {
		t.Fatalf("Run() error = %v, want the bot's own pull request accepted whatever the login's case", err)
	}
	if w := f.writes(); len(w) != 3 {
		t.Errorf("writes = %q, want tree, commit and branch update", w)
	}
}
