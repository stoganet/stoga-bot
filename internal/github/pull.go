package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	gh "github.com/google/go-github/v93/github"

	"github.com/stoganet/stoga-bot/internal/agent"
)

const (
	branchPrefix      = "stoga-bot/"
	maxChangedFiles   = 20
	maxChangeBytes    = 1 << 20
	maxTitleBytes     = 200
	maxBodyBytes      = 30 << 10
	modeFile          = "100644"
	modeExecutable    = "100755"
	workflowDirPrefix = ".github/workflows/"
)

var (
	branchName       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,49}$`)
	conventionalType = regexp.MustCompile(`^(feat|fix|chore|docs|refactor|test|ci|perf|build)(\([a-z0-9-]+\))?!?: \S`)
)

type fileChange struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type openPullRequestInput struct {
	Repo   string       `json:"repo"`
	Branch string       `json:"branch"`
	Title  string       `json:"title"`
	Body   string       `json:"body"`
	Files  []fileChange `json:"files"`
}

type openPullRequestOutput struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Branch string `json:"branch"`
}

type updatePullRequestInput struct {
	Repo    string       `json:"repo"`
	Number  int          `json:"number"`
	Message string       `json:"message"`
	Files   []fileChange `json:"files"`
}

type updatePullRequestOutput struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Commit string `json:"commit"`
}

func (in *openPullRequestInput) repo() string   { return in.Repo }
func (in *updatePullRequestInput) repo() string { return in.Repo }

func (c *Client) openPullRequest(ctx context.Context, input json.RawMessage) (string, error) {
	var in openPullRequestInput
	if err := decode(input, &in); err != nil {
		return "", err
	}
	if err := checkPullRequest(&in); err != nil {
		return "", err
	}
	repo, err := c.publicRepo(ctx, in.Repo)
	if err != nil {
		return "", err
	}
	head, resp, err := repo.api.Repositories.GetBranch(ctx, c.owner, repo.name, repo.branch, 0)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		if repo.empty {
			return "", errors.New("the repository has no commits to branch from")
		}
		return "", errors.New("repository not found")
	}
	if err != nil {
		// GetBranch returns a plain error for a failed status, so the status is rebuilt from resp.
		// TODO: drop this once https://github.com/google/go-github/pull/4763 is released.
		if resp != nil && resp.StatusCode != http.StatusOK {
			err = &gh.ErrorResponse{Response: resp.Response}
		}
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("get default branch", err)
	}
	baseCommit := head.GetCommit().GetSHA()
	baseTree := head.GetCommit().GetCommit().GetTree().GetSHA()

	entries, err := c.treeEntries(ctx, repo, baseTree, in.Files)
	if err != nil {
		return "", err
	}
	tree, _, err := repo.api.Git.CreateTree(ctx, c.owner, repo.name, baseTree, entries)
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("create tree", err)
	}
	commit, _, err := repo.api.Git.CreateCommit(ctx, c.owner, repo.name, gh.Commit{
		Message: new(in.Title),
		Tree:    &gh.Tree{SHA: tree.SHA},
		Parents: []*gh.Commit{{SHA: new(baseCommit)}},
	}, nil)
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("create commit", err)
	}

	// CreateRef fails if the branch exists, so an existing branch is never moved.
	branch := branchPrefix + in.Branch
	_, _, err = repo.api.Git.CreateRef(ctx, c.owner, repo.name, gh.CreateRef{Ref: "refs/heads/" + branch, SHA: commit.GetSHA()})
	if errResp, ok := errors.AsType[*gh.ErrorResponse](err); ok && errResp.Response != nil && errResp.Response.StatusCode == http.StatusUnprocessableEntity {
		return "", errors.New("that branch already exists; pick another branch name")
	}
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("create branch", err)
	}

	pr, _, err := repo.api.PullRequests.Create(ctx, c.owner, repo.name, gh.CreatePullRequest{
		Title: new(in.Title),
		Head:  branch,
		Base:  repo.branch,
		Body:  new(in.Body),
	})
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", fmt.Errorf("the branch was created, but %w", apiError("open the pull request", err))
	}
	return agent.EncodeOutput(openPullRequestOutput{Number: pr.GetNumber(), URL: pr.GetHTMLURL(), Branch: branch})
}

func (c *Client) updatePullRequest(ctx context.Context, input json.RawMessage) (string, error) {
	var in updatePullRequestInput
	if err := decode(input, &in); err != nil {
		return "", err
	}
	if in.Number <= 0 {
		return "", errors.New("number must be a pull request number")
	}
	if err := checkCommitMessage("message", in.Message); err != nil {
		return "", err
	}
	if err := checkFiles(in.Files); err != nil {
		return "", err
	}
	repo, err := c.publicRepo(ctx, in.Repo)
	if err != nil {
		return "", err
	}
	pr, _, err := repo.api.PullRequests.Get(ctx, c.owner, repo.name, in.Number)
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("get pull request", err)
	}
	// Only the bot's own branches in this repository are written. A fork's branch is not this repository's,
	// even under the same name.
	branch := pr.GetHead().GetRef()
	if !strings.EqualFold(pr.GetHead().GetRepo().GetFullName(), c.owner+"/"+repo.name) || !strings.HasPrefix(branch, branchPrefix) {
		return "", fmt.Errorf("pull request #%d is not from a %s branch, so it cannot be changed", in.Number, branchPrefix)
	}
	if login := c.botLogin(); login == "" || !isBot(pr.GetUser()) || !strings.EqualFold(pr.GetUser().GetLogin(), login) {
		return "", fmt.Errorf("pull request #%d was not opened by the bot, so it cannot be changed", in.Number)
	}
	if pr.GetState() != "open" {
		return "", fmt.Errorf("pull request #%d is not open", in.Number)
	}
	headSHA := pr.GetHead().GetSHA()
	head, _, err := repo.api.Git.GetCommit(ctx, c.owner, repo.name, headSHA)
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("get the branch's commit", err)
	}
	baseTree := head.GetTree().GetSHA()

	entries, err := c.treeEntries(ctx, repo, baseTree, in.Files)
	if err != nil {
		return "", err
	}
	tree, _, err := repo.api.Git.CreateTree(ctx, c.owner, repo.name, baseTree, entries)
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("create tree", err)
	}
	commit, _, err := repo.api.Git.CreateCommit(ctx, c.owner, repo.name, gh.Commit{
		Message: new(in.Message),
		Tree:    &gh.Tree{SHA: tree.SHA},
		Parents: []*gh.Commit{{SHA: new(headSHA)}},
	}, nil)
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("create commit", err)
	}

	// Without force, GitHub moves the branch only if the new commit follows its current one, so nothing on it is
	// ever lost, and a push made meanwhile makes this fail instead of being overwritten.
	_, _, err = repo.api.Git.UpdateRef(ctx, c.owner, repo.name, "refs/heads/"+branch, gh.UpdateRef{SHA: commit.GetSHA(), Force: new(false)})
	if errResp, ok := errors.AsType[*gh.ErrorResponse](err); ok && errResp.Response != nil && errResp.Response.StatusCode == http.StatusUnprocessableEntity {
		return "", errors.New("the branch changed while the commit was made; read the pull request again and retry")
	}
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return "", apiError("update the branch", err)
	}
	return agent.EncodeOutput(updatePullRequestOutput{Number: pr.GetNumber(), URL: pr.GetHTMLURL(), Commit: commit.GetSHA()})
}

// checkPullRequest validates everything that needs no GitHub call, so a bad request writes nothing.
func checkPullRequest(in *openPullRequestInput) error {
	if !branchName.MatchString(in.Branch) {
		return errors.New("invalid branch: use 1-50 lowercase letters, digits and hyphens, starting with a letter or digit")
	}
	if err := checkCommitMessage("title", in.Title); err != nil {
		return err
	}
	if strings.TrimSpace(in.Body) == "" {
		return errors.New("body is required: say what changes and why")
	}
	if len(in.Body) > maxBodyBytes {
		return fmt.Errorf("body is longer than %d bytes", maxBodyBytes)
	}
	return checkFiles(in.Files)
}

func checkCommitMessage(field, msg string) error {
	if len(msg) > maxTitleBytes || strings.ContainsAny(msg, "\r\n") || !conventionalType.MatchString(msg) {
		return fmt.Errorf("invalid %s: want one conventional commit line under %d bytes, for example fix(matrix): stop typing on failure", field, maxTitleBytes)
	}
	return nil
}

// checkFiles cleans each path in place and refuses changes no write tool may make.
func checkFiles(files []fileChange) error {
	if len(files) == 0 {
		return errors.New("files is required")
	}
	if len(files) > maxChangedFiles {
		return fmt.Errorf("at most %d files per commit", maxChangedFiles)
	}
	seen := make(map[string]bool, len(files))
	size := 0
	for i := range files {
		p, err := cleanPath(files[i].Path)
		if err != nil {
			return fmt.Errorf("files[%d]: %w", i, err)
		}
		if p == "" {
			return fmt.Errorf("files[%d] has no path", i)
		}
		if strings.HasPrefix(strings.ToLower(p), workflowDirPrefix) {
			return fmt.Errorf("files[%d]: files under .github/workflows cannot be changed", i)
		}
		if seen[p] {
			return fmt.Errorf("files[%d]: the path is given twice", i)
		}
		seen[p] = true
		files[i].Path = p
		content := files[i].Content
		if content == "" {
			return fmt.Errorf("files[%d] has no content; empty files cannot be written", i)
		}
		if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
			return fmt.Errorf("files[%d]: only text files can be written", i)
		}
		if size += len(content); size > maxChangeBytes {
			return fmt.Errorf("the files are larger than %d bytes together", maxChangeBytes)
		}
	}
	return nil
}

// treeEntries turns the changes into tree entries, keeping an existing file's executable bit and refusing paths
// that are not plain files, such as symlinks, directories and submodules.
func (c *Client) treeEntries(ctx context.Context, repo repoRef, baseTree string, files []fileChange) ([]*gh.TreeEntry, error) {
	tree, _, err := repo.api.Git.GetTree(ctx, c.owner, repo.name, baseTree, true)
	if err != nil {
		c.forgetInstallation(ctx, repo.api, err)
		return nil, apiError("read the file tree", err)
	}
	// A cut list could leave out a symlink or submodule at a given path, so the checks below would miss it.
	if tree.GetTruncated() {
		return nil, errors.New("the repository is too large for GitHub to list, so its files cannot be checked before writing")
	}
	existing := make(map[string]*gh.TreeEntry, len(tree.Entries))
	for _, e := range tree.Entries {
		existing[e.GetPath()] = e
	}
	entries := make([]*gh.TreeEntry, 0, len(files))
	for i, f := range files {
		mode := modeFile
		if e := existing[f.Path]; e != nil {
			switch e.GetMode() {
			case modeFile:
			case modeExecutable:
				mode = modeExecutable
			default:
				return nil, fmt.Errorf("files[%d]: the path is not a regular file and cannot be written", i)
			}
		}
		// A parent path that is a file or submodule would make GitHub reject the tree with a vaguer error.
		for dir := f.Path; strings.Contains(dir, "/"); {
			dir = dir[:strings.LastIndex(dir, "/")]
			if e := existing[dir]; e != nil && e.GetType() != "tree" {
				return nil, fmt.Errorf("files[%d]: a parent of the path is not a directory", i)
			}
		}
		entries = append(entries, &gh.TreeEntry{Path: new(f.Path), Mode: new(mode), Type: new("blob"), Content: new(f.Content)})
	}
	return entries, nil
}
