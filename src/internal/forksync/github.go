package forksync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultGHCommandTimeout = 30 * time.Second
	defaultGHSyncTimeout    = 45 * time.Second
)

// RemoteBranch holds branch metadata retrieved from GitHub.
type RemoteBranch struct {
	Name      string
	SHA       string
	Protected bool
}

// PullRequest holds the subset of GitHub pull request fields needed to decide
// whether a branch's work has been merged.
type PullRequest struct {
	Number           int
	State            string
	MergedAt         string
	URL              string
	HeadRef          string
	HeadSHA          string
	HeadRepoFullName string
	BaseRef          string
}

// IsOpen reports whether the pull request is currently open.
func (p PullRequest) IsOpen() bool {
	return strings.EqualFold(strings.TrimSpace(p.State), "open")
}

// IsMerged reports whether the pull request was merged.
func (p PullRequest) IsMerged() bool {
	return strings.TrimSpace(p.MergedAt) != ""
}

// GHClient executes read and write GitHub operations through the `gh` CLI.
type GHClient struct {
	Bin            string
	CommandTimeout time.Duration
	SyncTimeout    time.Duration
}

// NewGHClient creates a GHClient with default timeouts and resolves the `gh` binary.
func NewGHClient() *GHClient {
	return &GHClient{
		Bin:            findGHBinary(),
		CommandTimeout: defaultGHCommandTimeout,
		SyncTimeout:    defaultGHSyncTimeout,
	}
}

func findGHBinary() string {
	if p, err := exec.LookPath("gh"); err == nil && p != "" {
		return p
	}
	candidates := []string{
		"/usr/bin/gh",
		"/usr/local/bin/gh",
		"/opt/homebrew/bin/gh",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "gh"))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c
		}
	}
	return "gh"
}

func (c *GHClient) commandTimeout() time.Duration {
	if c.CommandTimeout > 0 {
		return c.CommandTimeout
	}
	return defaultGHCommandTimeout
}

func (c *GHClient) syncTimeout() time.Duration {
	if c.SyncTimeout > 0 {
		return c.SyncTimeout
	}
	return defaultGHSyncTimeout
}

func (c *GHClient) bin() string {
	if c.Bin != "" {
		return c.Bin
	}
	return findGHBinary()
}

func (c *GHClient) runGH(ctx context.Context, timeout time.Duration, host string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, c.bin(), args...)
	env := append(os.Environ(),
		"GH_PROMPT_DISABLED=1",
		"GH_PAGER=cat",
		"NO_COLOR=1",
	)
	if host != "" && !strings.EqualFold(host, "github.com") {
		env = append(env, "GH_HOST="+host)
	}
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	return strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()), err
}

// DefaultBranch fetches the repository's default branch name from GitHub.
func (c *GHClient) DefaultBranch(ctx context.Context, repo RepoSlug) (string, error) {
	endpoint := fmt.Sprintf("repos/%s/%s", url.PathEscape(repo.Owner), url.PathEscape(repo.Name))
	out, stderr, err := c.runGH(ctx, c.commandTimeout(), repo.Host, "api", endpoint)
	if err != nil {
		return "", formatGHError("api "+endpoint, err, stderr)
	}
	var payload struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		return "", fmt.Errorf("failed to parse GitHub repo metadata for %s: %w", repo.FullName(), err)
	}
	if strings.TrimSpace(payload.DefaultBranch) == "" {
		return "", fmt.Errorf("GitHub repo metadata for %s did not include default_branch", repo.FullName())
	}
	return strings.TrimSpace(payload.DefaultBranch), nil
}

type ghBranchPayload struct {
	Name      string `json:"name"`
	Protected bool   `json:"protected"`
	Commit    struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

// GetBranch fetches a single branch from GitHub. If the branch does not exist
// (HTTP 404), it returns (RemoteBranch{}, false, nil).
func (c *GHClient) GetBranch(ctx context.Context, repo RepoSlug, branch string) (RemoteBranch, bool, error) {
	endpoint := fmt.Sprintf("repos/%s/%s/branches/%s",
		url.PathEscape(repo.Owner), url.PathEscape(repo.Name), EscapeBranchRefPath(branch))
	out, stderr, err := c.runGH(ctx, c.commandTimeout(), repo.Host, "api", endpoint)
	if err != nil {
		if isGHNotFound(stderr, out) {
			return RemoteBranch{}, false, nil
		}
		return RemoteBranch{}, false, formatGHError("api "+endpoint, err, stderr)
	}
	var payload ghBranchPayload
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		return RemoteBranch{}, false, fmt.Errorf("failed to parse branch %s on %s: %w", branch, repo.FullName(), err)
	}
	name := payload.Name
	if name == "" {
		name = branch
	}
	return RemoteBranch{
		Name:      name,
		SHA:       payload.Commit.SHA,
		Protected: payload.Protected,
	}, true, nil
}

// ListBranches lists all branches on repo via paginated GitHub REST API.
func (c *GHClient) ListBranches(ctx context.Context, repo RepoSlug) ([]RemoteBranch, error) {
	endpoint := fmt.Sprintf("repos/%s/%s/branches?per_page=100", url.PathEscape(repo.Owner), url.PathEscape(repo.Name))
	out, stderr, err := c.runGH(ctx, c.commandTimeout(), repo.Host, "api", "--paginate", endpoint)
	if err != nil {
		return nil, formatGHError("api --paginate "+endpoint, err, stderr)
	}
	rawBranches, err := decodeConcatenatedJSONArrays[ghBranchPayload](out)
	if err != nil {
		return nil, fmt.Errorf("failed to parse branches for %s: %w", repo.FullName(), err)
	}
	branches := make([]RemoteBranch, 0, len(rawBranches))
	for _, b := range rawBranches {
		if b.Name == "" {
			continue
		}
		branches = append(branches, RemoteBranch{
			Name:      b.Name,
			SHA:       b.Commit.SHA,
			Protected: b.Protected,
		})
	}
	return branches, nil
}

type ghPullPayload struct {
	Number   int     `json:"number"`
	State    string  `json:"state"`
	MergedAt *string `json:"merged_at"`
	HTMLURL  string  `json:"html_url"`
	Head     struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// ListPullsForHead lists all pull requests on prRepo matching head=<headOwner>:<branch>.
func (c *GHClient) ListPullsForHead(ctx context.Context, prRepo RepoSlug, headOwner, branch string) ([]PullRequest, error) {
	headFilter := url.QueryEscape(headOwner + ":" + branch)
	endpoint := fmt.Sprintf("repos/%s/%s/pulls?state=all&head=%s&per_page=100",
		url.PathEscape(prRepo.Owner), url.PathEscape(prRepo.Name), headFilter)
	out, stderr, err := c.runGH(ctx, c.commandTimeout(), prRepo.Host, "api", "--paginate", endpoint)
	if err != nil {
		return nil, formatGHError("api --paginate "+endpoint, err, stderr)
	}
	rawPRs, err := decodeConcatenatedJSONArrays[ghPullPayload](out)
	if err != nil {
		return nil, fmt.Errorf("failed to parse pull requests for %s:%s on %s: %w", headOwner, branch, prRepo.FullName(), err)
	}
	prs := make([]PullRequest, 0, len(rawPRs))
	for _, p := range rawPRs {
		mergedAt := ""
		if p.MergedAt != nil {
			mergedAt = *p.MergedAt
		}
		headRepoFullName := ""
		if p.Head.Repo != nil {
			headRepoFullName = p.Head.Repo.FullName
		}
		prs = append(prs, PullRequest{
			Number:           p.Number,
			State:            p.State,
			MergedAt:         mergedAt,
			URL:              p.HTMLURL,
			HeadRef:          p.Head.Ref,
			HeadSHA:          p.Head.SHA,
			HeadRepoFullName: headRepoFullName,
			BaseRef:          p.Base.Ref,
		})
	}
	return prs, nil
}

// RepoSync fast-forwards fork's branch from source using `gh repo sync` (never --force).
func (c *GHClient) RepoSync(ctx context.Context, fork, source RepoSlug, branch string) error {
	args := []string{"repo", "sync", fork.FullName(), "--source", source.FullName(), "--branch", branch}
	_, stderr, err := c.runGH(ctx, c.syncTimeout(), fork.Host, args...)
	if err != nil {
		return formatGHError(strings.Join(args, " "), err, stderr)
	}
	return nil
}

// DeleteBranch deletes refs/heads/<branch> on repo via GitHub REST API.
// If GitHub reports that the reference does not exist (422), alreadyGone is true and err is nil.
func (c *GHClient) DeleteBranch(ctx context.Context, repo RepoSlug, branch string) (alreadyGone bool, err error) {
	endpoint := fmt.Sprintf("repos/%s/%s/git/refs/heads/%s",
		url.PathEscape(repo.Owner), url.PathEscape(repo.Name), EscapeBranchRefPath(branch))
	out, stderr, err := c.runGH(ctx, c.commandTimeout(), repo.Host, "api", "-X", "DELETE", endpoint)
	if err != nil {
		combined := strings.ToLower(stderr + "\n" + out)
		if strings.Contains(combined, "reference does not exist") || strings.Contains(combined, "404") {
			return true, nil
		}
		return false, formatGHError("api -X DELETE "+endpoint, err, stderr)
	}
	return false, nil
}

// decodeConcatenatedJSONArrays parses one or more back-to-back JSON arrays
// (as produced by `gh api --paginate`) into a single flat slice.
func decodeConcatenatedJSONArrays[T any](raw string) ([]T, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	var all []T
	for {
		var page []T
		if err := dec.Decode(&page); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		all = append(all, page...)
	}
	return all, nil
}

func isGHNotFound(stderr, stdout string) bool {
	combined := strings.ToLower(stderr + "\n" + stdout)
	return strings.Contains(combined, "http 404") ||
		strings.Contains(combined, "branch not found") ||
		strings.Contains(combined, `"status":"404"`) ||
		strings.Contains(combined, `"status": "404"`)
}

func formatGHError(op string, err error, stderr string) error {
	if stderr != "" {
		return fmt.Errorf("gh %s failed: %s (%w)", op, stderr, err)
	}
	return fmt.Errorf("gh %s failed: %w", op, err)
}
