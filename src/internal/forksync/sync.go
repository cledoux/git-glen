package forksync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"git-glen/internal/gitcfg"
	"git-glen/worktree"
)

const (
	gitDefaultTimeout = 30 * time.Second
	gitFetchTimeout   = 45 * time.Second
)

// GitHubClient is the consumer-side interface for GitHub operations used by SyncRepo.
type GitHubClient interface {
	DefaultBranch(ctx context.Context, repo RepoSlug) (string, error)
	GetBranch(ctx context.Context, repo RepoSlug, branch string) (RemoteBranch, bool, error)
	ListBranches(ctx context.Context, repo RepoSlug) ([]RemoteBranch, error)
	ListPullsForHead(ctx context.Context, prRepo RepoSlug, headOwner, branch string) ([]PullRequest, error)
	RepoSync(ctx context.Context, fork, source RepoSlug, branch string) error
	DeleteBranch(ctx context.Context, repo RepoSlug, branch string) (alreadyGone bool, err error)
}

// Mode describes whether a repository is synced as a fork or a single-remote clone.
type Mode string

const (
	ModeFork         Mode = "fork"
	ModeSingleRemote Mode = "single-remote"
)

// Options configures a single-repository sync run.
type Options struct {
	Dir    string
	DryRun bool
	GitHub GitHubClient
}

// RefSyncStatus summarizes the outcome of syncing a default branch (local or fork).
type RefSyncStatus struct {
	Status string `json:"status"` // "up_to_date", "fast_forwarded", "would_fast_forward", "synced", "would_sync", "skipped", "error"
	OldSHA string `json:"old_sha,omitempty"`
	NewSHA string `json:"new_sha,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// BranchOutcome classifies what happened to a non-default branch during sync.
type BranchOutcome string

const (
	OutcomeCleaned      BranchOutcome = "cleaned"
	OutcomeWouldClean   BranchOutcome = "would_clean"
	OutcomePartial      BranchOutcome = "partial"
	OutcomeWouldPartial BranchOutcome = "would_partial"
	OutcomeKept         BranchOutcome = "kept"
	OutcomeError        BranchOutcome = "error"
)

// BranchReport records the decision and actions taken for one non-default branch.
type BranchReport struct {
	Branch        string        `json:"branch"`
	Outcome       BranchOutcome `json:"outcome"`
	PRNumber      int           `json:"pr_number,omitempty"`
	PRURL         string        `json:"pr_url,omitempty"`
	RemoteDeleted bool          `json:"remote_deleted,omitempty"`
	LocalRemoved  bool          `json:"local_removed,omitempty"`
	WorktreePath  string        `json:"worktree_path,omitempty"`
	Reason        string        `json:"reason"`
}

// Report is the structured result of SyncRepo.
type Report struct {
	RepoDir       string         `json:"repo_dir"`
	Mode          Mode           `json:"mode"`
	DefaultBranch string         `json:"default_branch"`
	Origin        string         `json:"origin"`
	Upstream      string         `json:"upstream,omitempty"`
	DryRun        bool           `json:"dry_run,omitempty"`
	LocalMain     RefSyncStatus  `json:"local_main"`
	ForkMain      *RefSyncStatus `json:"fork_main,omitempty"`
	Branches      []BranchReport `json:"branches,omitempty"`
	Warnings      []string       `json:"warnings,omitempty"`
	Errors        []string       `json:"errors,omitempty"`
}

// HasErrors reports whether any hard failure occurred during the sync run.
func (r *Report) HasErrors() bool {
	if r == nil {
		return false
	}
	if len(r.Errors) > 0 || r.LocalMain.Status == "error" {
		return true
	}
	if r.ForkMain != nil && r.ForkMain.Status == "error" {
		return true
	}
	for _, b := range r.Branches {
		if b.Outcome == OutcomeError {
			return true
		}
	}
	return false
}

// SyncRepo synchronizes one repository (fork or single-remote): fast-forwards
// its local default branch, syncs the fork's default branch via `gh repo sync`
// when an upstream remote exists, deletes merged remote branches whose tips
// still match their merged PR head SHA, and removes clean local worktrees and
// branches with no commits beyond the merged PR head.
func SyncRepo(ctx context.Context, opts Options) (*Report, error) {
	topo, err := worktree.DiscoverTopology("", opts.Dir)
	if err != nil {
		return nil, err
	}

	gh := opts.GitHub
	if gh == nil {
		gh = NewGHClient()
	}

	originURL, err := getRemoteURL(ctx, topo.RepoDir, "origin")
	if err != nil || originURL == "" {
		return nil, fmt.Errorf("repository at %s has no 'origin' remote configured", topo.BaseDir)
	}
	originSlug, err := ParseGitHubRemote(originURL)
	if err != nil {
		return nil, fmt.Errorf("origin remote: %w", err)
	}

	upstreamURL, _ := getRemoteURL(ctx, topo.RepoDir, "upstream")

	mode := ModeSingleRemote
	syncRemote := "origin"
	prRepo := originSlug
	headRepo := originSlug
	var upstreamSlug RepoSlug

	if upstreamURL != "" {
		parsedUpstream, err := ParseGitHubRemote(upstreamURL)
		if err != nil {
			return nil, fmt.Errorf("upstream remote: %w", err)
		}
		if !strings.EqualFold(originSlug.Host, parsedUpstream.Host) {
			return nil, fmt.Errorf("origin (%s) and upstream (%s) use different hosts", originSlug.Host, parsedUpstream.Host)
		}
		if !originSlug.Equal(parsedUpstream) {
			mode = ModeFork
			syncRemote = "upstream"
			prRepo = parsedUpstream
			upstreamSlug = parsedUpstream
		}
	}

	report := &Report{
		RepoDir: topo.BaseDir,
		Mode:    mode,
		Origin:  originSlug.FullName(),
		DryRun:  opts.DryRun,
	}
	if mode == ModeFork {
		report.Upstream = upstreamSlug.FullName()
	}

	defaultBranch, err := resolveDefaultBranch(ctx, topo, prRepo, gh)
	if err != nil {
		return nil, err
	}
	report.DefaultBranch = defaultBranch

	mgr := worktree.NewManager(topo.RepoDir)
	wts, err := mgr.ListWorktrees(ctx)
	if err != nil {
		return nil, err
	}
	wtByBranch := indexWorktreesByBranch(wts)

	// Step 1: Fetch sync source default branch and fast-forward local default branch.
	targetSHA, err := fetchDefaultBranchTarget(ctx, topo.RepoDir, syncRemote, prRepo, defaultBranch, opts.DryRun, gh)
	if err != nil {
		report.LocalMain = RefSyncStatus{
			Status: "error",
			Detail: err.Error(),
		}
		report.Errors = append(report.Errors, err.Error())
	} else {
		report.LocalMain = syncLocalDefaultBranch(ctx, topo, syncRemote, defaultBranch, targetSHA, wtByBranch, opts.DryRun)
	}

	// Step 2: List fork branches (in fork mode) and sync fork default branch.
	var forkBranches map[string]RemoteBranch
	forkListFailed := false
	if mode == ModeFork {
		remoteList, err := gh.ListBranches(ctx, originSlug)
		if err != nil {
			forkListFailed = true
			msg := fmt.Sprintf("failed to list fork branches on %s: %v", originSlug.FullName(), err)
			report.Errors = append(report.Errors, msg)
			report.ForkMain = &RefSyncStatus{Status: "error", Detail: msg}
		} else {
			forkBranches = make(map[string]RemoteBranch, len(remoteList))
			for _, rb := range remoteList {
				forkBranches[rb.Name] = rb
			}
			report.ForkMain = syncForkDefaultBranch(ctx, gh, originSlug, upstreamSlug, defaultBranch, targetSHA, forkBranches, opts.DryRun)
		}
	}

	// Step 3: Evaluate non-default candidate branches and clean up merged ones safely.
	if !forkListFailed {
		localBranches, err := listLocalBranches(ctx, topo.RepoDir)
		if err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("failed to list local branches: %v", err))
			return report, nil
		}

		candidates := collectCandidateBranches(ctx, mode, defaultBranch, originSlug, forkBranches, localBranches, gh)
		for _, cand := range candidates {
			br := processCandidateBranch(ctx, topo, mgr, gh, prRepo, headRepo, cand, wtByBranch, opts.DryRun)
			report.Branches = append(report.Branches, br)
		}
	}

	// Step 4: Best-effort prune of local remote-tracking refs on origin.
	if !opts.DryRun {
		if _, err := runGit(ctx, gitFetchTimeout, topo.RepoDir, "", "fetch", "--prune", "--no-tags", "origin"); err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("could not prune origin remote-tracking refs: %v", err))
		}
	}

	return report, nil
}

type branchCandidate struct {
	name      string
	hasRemote bool
	remote    RemoteBranch
	remoteErr error
	hasLocal  bool
	localSHA  string
}

func resolveDefaultBranch(ctx context.Context, topo *worktree.Topology, prRepo RepoSlug, gh GitHubClient) (string, error) {
	if repo, ok := gitcfg.Discover(topo.BaseDir); ok {
		if explicit, err := runGit(ctx, gitDefaultTimeout, topo.RepoDir, "", "config", "--local", "--get", "glen.defaultBranch"); err == nil && strings.TrimSpace(explicit) != "" {
			return strings.TrimSpace(explicit), nil
		}
		if b, err := gh.DefaultBranch(ctx, prRepo); err == nil && b != "" {
			return b, nil
		}
		if cfg := gitcfg.Load(repo); cfg.DefaultBranch != "" {
			return cfg.DefaultBranch, nil
		}
	}
	if b, err := gh.DefaultBranch(ctx, prRepo); err == nil && b != "" {
		return b, nil
	}
	return "main", nil
}

func fetchDefaultBranchTarget(ctx context.Context, repoDir, syncRemote string, prRepo RepoSlug, defaultBranch string, dryRun bool, gh GitHubClient) (string, error) {
	if dryRun {
		rb, exists, err := gh.GetBranch(ctx, prRepo, defaultBranch)
		if err != nil {
			return "", fmt.Errorf("failed to inspect %s/%s: %w", prRepo.FullName(), defaultBranch, err)
		}
		if !exists || rb.SHA == "" {
			return "", fmt.Errorf("default branch %q not found on %s", defaultBranch, prRepo.FullName())
		}
		return rb.SHA, nil
	}

	refspec := fmt.Sprintf("+refs/heads/%s:refs/remotes/%s/%s", defaultBranch, syncRemote, defaultBranch)
	if _, err := runGit(ctx, gitFetchTimeout, repoDir, "", "fetch", "--no-tags", syncRemote, refspec); err != nil {
		return "", fmt.Errorf("failed to fetch %s/%s: %w", syncRemote, defaultBranch, err)
	}
	targetSHA, err := runGit(ctx, gitDefaultTimeout, repoDir, "", "rev-parse", "--verify", fmt.Sprintf("refs/remotes/%s/%s", syncRemote, defaultBranch))
	if err != nil {
		return "", fmt.Errorf("failed to resolve refs/remotes/%s/%s after fetch: %w", syncRemote, defaultBranch, err)
	}
	return targetSHA, nil
}

func syncLocalDefaultBranch(ctx context.Context, topo *worktree.Topology, syncRemote, defaultBranch, targetSHA string, wtByBranch map[string]worktree.WorktreeInfo, dryRun bool) RefSyncStatus {
	localRef := "refs/heads/" + defaultBranch
	localSHA, err := runGit(ctx, gitDefaultTimeout, topo.RepoDir, "", "rev-parse", "--verify", localRef)
	if err != nil {
		return RefSyncStatus{
			Status: "skipped",
			NewSHA: targetSHA,
			Detail: fmt.Sprintf("local branch %s does not exist", defaultBranch),
		}
	}
	if localSHA == targetSHA {
		return RefSyncStatus{
			Status: "up_to_date",
			OldSHA: localSHA,
			NewSHA: targetSHA,
		}
	}

	// Verify targetSHA is present locally (may be absent during --dry-run because we skip git fetch).
	targetLocal := commitExistsLocally(ctx, topo.RepoDir, targetSHA)
	if !targetLocal && dryRun {
		if wt, checkedOut := wtByBranch[defaultBranch]; checkedOut {
			if reason := checkWorktreeCleanAndIdle(ctx, wt.Path); reason != "" {
				return RefSyncStatus{
					Status: "skipped",
					OldSHA: localSHA,
					NewSHA: targetSHA,
					Detail: fmt.Sprintf("local %s worktree is not clean (%s)", defaultBranch, reason),
				}
			}
		}
		return RefSyncStatus{
			Status: "would_fast_forward",
			OldSHA: localSHA,
			NewSHA: targetSHA,
			Detail: fmt.Sprintf("would fetch %s/%s and fast-forward %s..%s", syncRemote, defaultBranch, shortSHA(localSHA), shortSHA(targetSHA)),
		}
	}

	if !isAncestor(ctx, topo.RepoDir, localSHA, targetSHA) {
		ahead, behind := aheadBehind(ctx, topo.RepoDir, localSHA, targetSHA)
		return RefSyncStatus{
			Status: "error",
			OldSHA: localSHA,
			NewSHA: targetSHA,
			Detail: fmt.Sprintf("local %s diverged from %s/%s (ahead %d, behind %d); refusing to force-reset", defaultBranch, syncRemote, defaultBranch, ahead, behind),
		}
	}

	if wt, checkedOut := wtByBranch[defaultBranch]; checkedOut {
		if reason := checkWorktreeCleanAndIdle(ctx, wt.Path); reason != "" {
			return RefSyncStatus{
				Status: "skipped",
				OldSHA: localSHA,
				NewSHA: targetSHA,
				Detail: fmt.Sprintf("local %s worktree is not clean (%s)", defaultBranch, reason),
			}
		}
		if dryRun {
			return RefSyncStatus{
				Status: "would_fast_forward",
				OldSHA: localSHA,
				NewSHA: targetSHA,
				Detail: fmt.Sprintf("%s..%s", shortSHA(localSHA), shortSHA(targetSHA)),
			}
		}
		remoteRef := fmt.Sprintf("refs/remotes/%s/%s", syncRemote, defaultBranch)
		if _, err := runGit(ctx, gitDefaultTimeout, topo.RepoDir, wt.Path, "merge", "--ff-only", remoteRef); err != nil {
			return RefSyncStatus{
				Status: "error",
				OldSHA: localSHA,
				NewSHA: targetSHA,
				Detail: fmt.Sprintf("failed to fast-forward local %s: %v", defaultBranch, err),
			}
		}
		return RefSyncStatus{
			Status: "fast_forwarded",
			OldSHA: localSHA,
			NewSHA: targetSHA,
			Detail: fmt.Sprintf("%s..%s", shortSHA(localSHA), shortSHA(targetSHA)),
		}
	}

	if dryRun {
		return RefSyncStatus{
			Status: "would_fast_forward",
			OldSHA: localSHA,
			NewSHA: targetSHA,
			Detail: fmt.Sprintf("%s..%s (not checked out)", shortSHA(localSHA), shortSHA(targetSHA)),
		}
	}
	if _, err := runGit(ctx, gitDefaultTimeout, topo.RepoDir, "", "update-ref", localRef, targetSHA, localSHA); err != nil {
		return RefSyncStatus{
			Status: "error",
			OldSHA: localSHA,
			NewSHA: targetSHA,
			Detail: fmt.Sprintf("failed to update %s: %v", localRef, err),
		}
	}
	return RefSyncStatus{
		Status: "fast_forwarded",
		OldSHA: localSHA,
		NewSHA: targetSHA,
		Detail: fmt.Sprintf("%s..%s", shortSHA(localSHA), shortSHA(targetSHA)),
	}
}

func syncForkDefaultBranch(ctx context.Context, gh GitHubClient, fork, upstream RepoSlug, defaultBranch, upstreamSHA string, forkBranches map[string]RemoteBranch, dryRun bool) *RefSyncStatus {
	forkMain, hasForkMain := forkBranches[defaultBranch]
	if hasForkMain && upstreamSHA != "" && forkMain.SHA == upstreamSHA {
		return &RefSyncStatus{
			Status: "up_to_date",
			OldSHA: forkMain.SHA,
			NewSHA: upstreamSHA,
		}
	}
	if dryRun {
		detail := fmt.Sprintf("would run gh repo sync %s --source %s --branch %s", fork.FullName(), upstream.FullName(), defaultBranch)
		if hasForkMain && upstreamSHA != "" {
			detail = fmt.Sprintf("%s -> %s", shortSHA(forkMain.SHA), shortSHA(upstreamSHA))
		}
		return &RefSyncStatus{
			Status: "would_sync",
			OldSHA: forkMain.SHA,
			NewSHA: upstreamSHA,
			Detail: detail,
		}
	}
	if err := gh.RepoSync(ctx, fork, upstream, defaultBranch); err != nil {
		return &RefSyncStatus{
			Status: "error",
			OldSHA: forkMain.SHA,
			NewSHA: upstreamSHA,
			Detail: fmt.Sprintf("fork %s sync refused/failed (not forced): %v", defaultBranch, err),
		}
	}
	detail := fmt.Sprintf("synced from %s", upstream.FullName())
	if forkMain.SHA != "" && upstreamSHA != "" {
		detail = fmt.Sprintf("%s..%s", shortSHA(forkMain.SHA), shortSHA(upstreamSHA))
	}
	return &RefSyncStatus{
		Status: "synced",
		OldSHA: forkMain.SHA,
		NewSHA: upstreamSHA,
		Detail: detail,
	}
}

func collectCandidateBranches(ctx context.Context, mode Mode, defaultBranch string, originSlug RepoSlug, forkBranches map[string]RemoteBranch, localBranches map[string]string, gh GitHubClient) []branchCandidate {
	names := make(map[string]struct{})
	if mode == ModeFork {
		for name := range forkBranches {
			if name != defaultBranch {
				names[name] = struct{}{}
			}
		}
	}
	for name := range localBranches {
		if name != defaultBranch {
			names[name] = struct{}{}
		}
	}

	sortedNames := make([]string, 0, len(names))
	for name := range names {
		sortedNames = append(sortedNames, name)
	}
	sort.Strings(sortedNames)

	candidates := make([]branchCandidate, 0, len(sortedNames))
	for _, name := range sortedNames {
		c := branchCandidate{name: name}
		if sha, ok := localBranches[name]; ok {
			c.hasLocal = true
			c.localSHA = sha
		}
		if mode == ModeFork {
			if rb, ok := forkBranches[name]; ok {
				c.hasRemote = true
				c.remote = rb
			}
		} else {
			// Single-remote mode: inspect origin only for our local branches so we
			// never sweep unrelated teammates' remote-only branches on shared repos.
			rb, exists, err := gh.GetBranch(ctx, originSlug, name)
			if err != nil {
				c.remoteErr = err
			} else if exists {
				c.hasRemote = true
				c.remote = rb
			}
		}
		candidates = append(candidates, c)
	}
	return candidates
}

type branchDecision struct {
	clean     bool
	matchedPR *PullRequest
	reason    string
}

func classifyBranch(branch string, headRepo, prRepo RepoSlug, hasRemote bool, remoteSHA, localSHA string, prs []PullRequest) branchDecision {
	var matching []PullRequest
	for _, pr := range prs {
		if pr.HeadRef != branch {
			continue
		}
		if pr.HeadRepoFullName == "" || !strings.EqualFold(pr.HeadRepoFullName, headRepo.FullName()) {
			continue
		}
		matching = append(matching, pr)
	}

	// Sort newest PR first (GitHub PR numbers increase monotonically per repo).
	sort.Slice(matching, func(i, j int) bool {
		return matching[i].Number > matching[j].Number
	})

	// 1. Any open PR always blocks cleanup.
	for i := range matching {
		if matching[i].IsOpen() {
			return branchDecision{
				clean:     false,
				matchedPR: &matching[i],
				reason:    fmt.Sprintf("open PR #%d", matching[i].Number),
			}
		}
	}

	// 2. Zero matching PRs: never touch.
	if len(matching) == 0 {
		if !hasRemote {
			return branchDecision{clean: false, reason: "local only (no PR)"}
		}
		return branchDecision{clean: false, reason: fmt.Sprintf("no PR on %s", prRepo.FullName())}
	}

	targetSHA := localSHA
	if hasRemote {
		targetSHA = remoteSHA
	}

	// 3. Check newest PR whose head SHA matches the branch tip.
	for i := range matching {
		if matching[i].HeadSHA == targetSHA {
			if matching[i].IsMerged() {
				return branchDecision{
					clean:     true,
					matchedPR: &matching[i],
					reason:    fmt.Sprintf("merged PR #%d", matching[i].Number),
				}
			}
			return branchDecision{
				clean:     false,
				matchedPR: &matching[i],
				reason:    fmt.Sprintf("closed without merging (PR #%d)", matching[i].Number),
			}
		}
	}

	// 4. No PR matches the current branch tip: distinguish head-moved-after-merge vs closed-unmerged.
	for i := range matching {
		if matching[i].IsMerged() {
			label := "local head"
			if hasRemote {
				label = "remote head"
			}
			return branchDecision{
				clean:     false,
				matchedPR: &matching[i],
				reason:    fmt.Sprintf("%s %s differs from merged PR #%d (%s)", label, shortSHA(targetSHA), matching[i].Number, shortSHA(matching[i].HeadSHA)),
			}
		}
	}

	return branchDecision{
		clean:     false,
		matchedPR: &matching[0],
		reason:    fmt.Sprintf("closed without merging (PR #%d)", matching[0].Number),
	}
}

func processCandidateBranch(ctx context.Context, topo *worktree.Topology, mgr *worktree.Manager, gh GitHubClient, prRepo, headRepo RepoSlug, cand branchCandidate, wtByBranch map[string]worktree.WorktreeInfo, dryRun bool) BranchReport {
	wt, hasWT := wtByBranch[cand.name]

	if cand.remoteErr != nil {
		return BranchReport{
			Branch:       cand.name,
			Outcome:      OutcomeError,
			WorktreePath: wt.Path,
			Reason:       fmt.Sprintf("failed to inspect origin branch: %v", cand.remoteErr),
		}
	}

	if cand.hasRemote && cand.remote.Protected {
		return BranchReport{
			Branch:       cand.name,
			Outcome:      OutcomeKept,
			WorktreePath: wt.Path,
			Reason:       "protected branch on origin",
		}
	}

	prs, err := gh.ListPullsForHead(ctx, prRepo, headRepo.Owner, cand.name)
	if err != nil {
		return BranchReport{
			Branch:       cand.name,
			Outcome:      OutcomeError,
			WorktreePath: wt.Path,
			Reason:       fmt.Sprintf("failed to query PRs on %s: %v", prRepo.FullName(), err),
		}
	}

	decision := classifyBranch(cand.name, headRepo, prRepo, cand.hasRemote, cand.remote.SHA, cand.localSHA, prs)
	br := BranchReport{
		Branch:       cand.name,
		WorktreePath: wt.Path,
	}
	if decision.matchedPR != nil {
		br.PRNumber = decision.matchedPR.Number
		br.PRURL = decision.matchedPR.URL
	}

	if !decision.clean {
		br.Outcome = OutcomeKept
		br.Reason = decision.reason
		return br
	}

	prHeadSHA := decision.matchedPR.HeadSHA

	// Before deleting a remote branch, if a local branch exists at a different
	// SHA and prHeadSHA isn't in the local object store yet, fetch the remote
	// branch into FETCH_HEAD so we can check whether local is strictly behind
	// (e.g. a maintainer pushed a commit to the PR before squash-merge).
	if cand.hasRemote && cand.hasLocal && cand.localSHA != prHeadSHA && !dryRun {
		if !commitExistsLocally(ctx, topo.RepoDir, prHeadSHA) {
			_, _ = runGit(ctx, gitFetchTimeout, topo.RepoDir, "", "fetch", "--no-tags", "origin", "refs/heads/"+cand.name)
		}
	}

	// Step 3a: Delete remote branch on origin if it exists.
	if cand.hasRemote {
		if !dryRun {
			if _, err := gh.DeleteBranch(ctx, headRepo, cand.name); err != nil {
				br.Outcome = OutcomeError
				br.Reason = fmt.Sprintf("failed to delete remote branch on %s: %v", headRepo.FullName(), err)
				return br
			}
			br.RemoteDeleted = true
		}
	}

	// Step 3b: If no local branch or worktree exists, we are done.
	if !cand.hasLocal && !hasWT {
		if dryRun {
			br.Outcome = OutcomeWouldClean
			br.Reason = fmt.Sprintf("would delete remote branch (%s)", decision.reason)
		} else {
			br.Outcome = OutcomeCleaned
			br.Reason = fmt.Sprintf("deleted remote branch (%s); no local branch", decision.reason)
		}
		return br
	}

	// Step 3c: Verify all local safety gates before removing local worktree/branch.
	keepReason := checkLocalCleanupSafety(ctx, topo, cand, prHeadSHA, wt, hasWT, dryRun)
	if keepReason != "" {
		if cand.hasRemote {
			if dryRun {
				br.Outcome = OutcomeWouldPartial
				br.Reason = fmt.Sprintf("would delete remote branch (%s); would keep local (%s)", decision.reason, keepReason)
			} else {
				br.Outcome = OutcomePartial
				br.Reason = fmt.Sprintf("deleted remote branch (%s); kept local (%s)", decision.reason, keepReason)
			}
		} else {
			br.Outcome = OutcomeKept
			br.Reason = fmt.Sprintf("%s; kept local (%s)", decision.reason, keepReason)
		}
		return br
	}

	// Step 3d: Remove local worktree and/or local branch.
	if dryRun {
		br.Outcome = OutcomeWouldClean
		switch {
		case cand.hasRemote && hasWT:
			br.Reason = fmt.Sprintf("would delete remote branch and remove local worktree & branch (%s)", decision.reason)
		case cand.hasRemote:
			br.Reason = fmt.Sprintf("would delete remote and local branch (%s)", decision.reason)
		case hasWT:
			br.Reason = fmt.Sprintf("would remove local worktree & branch (%s)", decision.reason)
		default:
			br.Reason = fmt.Sprintf("would delete local branch (%s)", decision.reason)
		}
		return br
	}

	if hasWT {
		if err := mgr.RemoveFeatureWorktree(ctx, wt.Path, cand.name); err != nil {
			br.Outcome = OutcomeError
			br.Reason = fmt.Sprintf("failed to remove local worktree %s: %v", wt.Path, err)
			return br
		}
		if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
			br.Outcome = OutcomeError
			br.Reason = fmt.Sprintf("worktree directory %s still exists after removal", wt.Path)
			return br
		}
		if _, err := runGit(ctx, gitDefaultTimeout, topo.RepoDir, "", "rev-parse", "--verify", "refs/heads/"+cand.name); err == nil {
			br.Outcome = OutcomeError
			br.Reason = fmt.Sprintf("local branch %s still exists after worktree removal", cand.name)
			return br
		}
		br.LocalRemoved = true
	} else if cand.hasLocal {
		if _, err := runGit(ctx, gitDefaultTimeout, topo.RepoDir, "", "branch", "-D", cand.name); err != nil {
			br.Outcome = OutcomeError
			br.Reason = fmt.Sprintf("failed to delete local branch %s: %v", cand.name, err)
			return br
		}
		br.LocalRemoved = true
	}

	br.Outcome = OutcomeCleaned
	switch {
	case cand.hasRemote && hasWT:
		br.Reason = fmt.Sprintf("deleted remote branch and removed local worktree & branch (%s)", decision.reason)
	case cand.hasRemote:
		br.Reason = fmt.Sprintf("deleted remote and local branch (%s)", decision.reason)
	case hasWT:
		br.Reason = fmt.Sprintf("removed local worktree & branch (%s)", decision.reason)
	default:
		br.Reason = fmt.Sprintf("deleted local branch (%s)", decision.reason)
	}
	return br
}

func checkLocalCleanupSafety(ctx context.Context, topo *worktree.Topology, cand branchCandidate, prHeadSHA string, wt worktree.WorktreeInfo, hasWT, dryRun bool) string {
	if hasWT {
		if !topo.IsBare && samePath(wt.Path, topo.BaseDir) {
			return "checked out in primary repository directory"
		}
		if wt.Locked {
			return "worktree is locked"
		}
		if reason := checkWorktreeCleanAndIdle(ctx, wt.Path); reason != "" {
			return reason
		}
	}

	if cand.hasLocal {
		if cand.localSHA == prHeadSHA {
			return ""
		}
		// Local-only orphan branches require exact commit equality.
		if !cand.hasRemote {
			return fmt.Sprintf("local head %s differs from merged PR head %s", shortSHA(cand.localSHA), shortSHA(prHeadSHA))
		}
		if !commitExistsLocally(ctx, topo.RepoDir, prHeadSHA) {
			if dryRun {
				return fmt.Sprintf("PR head %s not fetched locally (cannot verify ancestry in dry-run)", shortSHA(prHeadSHA))
			}
			return fmt.Sprintf("PR head %s unavailable locally; cannot verify local has no extra commits", shortSHA(prHeadSHA))
		}
		if !isAncestor(ctx, topo.RepoDir, cand.localSHA, prHeadSHA) {
			return "local branch has commits beyond merged PR head"
		}
	}

	return ""
}

func checkWorktreeCleanAndIdle(ctx context.Context, wtPath string) string {
	if op := inProgressGitOp(ctx, wtPath); op != "" {
		return op
	}
	out, err := runGitRaw(ctx, gitDefaultTimeout, "", wtPath, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return fmt.Sprintf("unable to verify cleanliness: %v", err)
	}
	if strings.TrimSpace(out) != "" {
		return "dirty working tree"
	}
	return ""
}

func inProgressGitOp(ctx context.Context, wtPath string) string {
	gitDir, err := runGit(ctx, gitDefaultTimeout, "", wtPath, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil || gitDir == "" {
		return ""
	}
	sentinels := []struct {
		name   string
		reason string
	}{
		{"rebase-merge", "rebase in progress"},
		{"rebase-apply", "rebase in progress"},
		{"REBASE_HEAD", "rebase in progress"},
		{"MERGE_HEAD", "merge in progress"},
		{"CHERRY_PICK_HEAD", "cherry-pick in progress"},
		{"REVERT_HEAD", "revert in progress"},
		{"BISECT_LOG", "bisect in progress"},
	}
	for _, s := range sentinels {
		if _, err := os.Stat(filepath.Join(gitDir, s.name)); err == nil {
			return s.reason
		}
	}
	return ""
}

func indexWorktreesByBranch(wts []worktree.WorktreeInfo) map[string]worktree.WorktreeInfo {
	m := make(map[string]worktree.WorktreeInfo, len(wts))
	for _, wt := range wts {
		if wt.Bare || wt.Branch == "" {
			continue
		}
		m[wt.Branch] = wt
	}
	return m
}

func listLocalBranches(ctx context.Context, repoDir string) (map[string]string, error) {
	out, err := runGit(ctx, gitDefaultTimeout, repoDir, "", "for-each-ref", "--format=%(refname:short)\t%(objectname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	branches := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			branches[parts[0]] = parts[1]
		}
	}
	return branches, nil
}

func getRemoteURL(ctx context.Context, repoDir, remote string) (string, error) {
	out, err := runGit(ctx, gitDefaultTimeout, repoDir, "", "config", "--get", fmt.Sprintf("remote.%s.url", remote))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func commitExistsLocally(ctx context.Context, repoDir, sha string) bool {
	if sha == "" {
		return false
	}
	_, err := runGit(ctx, gitDefaultTimeout, repoDir, "", "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

func isAncestor(ctx context.Context, repoDir, ancestorSHA, descendantSHA string) bool {
	if ancestorSHA == "" || descendantSHA == "" {
		return false
	}
	_, err := runGit(ctx, gitDefaultTimeout, repoDir, "", "merge-base", "--is-ancestor", ancestorSHA, descendantSHA)
	return err == nil
}

func aheadBehind(ctx context.Context, repoDir, leftSHA, rightSHA string) (ahead, behind int) {
	out, err := runGit(ctx, gitDefaultTimeout, repoDir, "", "rev-list", "--left-right", "--count", leftSHA+"..."+rightSHA)
	if err != nil {
		return 0, 0
	}
	_, _ = fmt.Sscanf(strings.TrimSpace(out), "%d\t%d", &ahead, &behind)
	return ahead, behind
}

func samePath(a, b string) bool {
	return evalCleanPath(a) == evalCleanPath(b)
}

func evalCleanPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func runGit(ctx context.Context, timeout time.Duration, repoDir, workDir string, args ...string) (string, error) {
	out, err := runGitRaw(ctx, timeout, repoDir, workDir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func runGitRaw(ctx context.Context, timeout time.Duration, repoDir, workDir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if workDir != "" {
		cmd = exec.CommandContext(ctx, "git", args...)
		cmd.Dir = workDir
	} else if worktree.IsBareRepo(repoDir) {
		cmd = exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + repoDir}, args...)...)
		cmd.Dir = repoDir
	} else {
		execDir := repoDir
		if filepath.Base(execDir) == ".git" {
			if info, err := os.Stat(execDir); err == nil && info.IsDir() {
				execDir = filepath.Dir(execDir)
			}
		}
		cmd = exec.CommandContext(ctx, "git", args...)
		cmd.Dir = execDir
	}
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_PAGER=cat",
	)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && strings.TrimSpace(stderr.String()) != "" {
			return "", fmt.Errorf("git %s failed: %s (%w)", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
		}
		return "", fmt.Errorf("git %s failed: %w", strings.Join(args, " "), err)
	}
	return stdout.String(), nil
}
