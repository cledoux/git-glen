package forksync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git-glen/internal/testutil"
	"git-glen/worktree"
)

func TestClassifyBranch(t *testing.T) {
	fork := RepoSlug{Host: "github.com", Owner: "user", Name: "repo"}
	upstream := RepoSlug{Host: "github.com", Owner: "org", Name: "repo"}

	tests := []struct {
		name      string
		branch    string
		hasRemote bool
		remoteSHA string
		localSHA  string
		prs       []PullRequest
		wantClean bool
		wantSub   string
	}{
		{
			name:      "OpenPR_BlocksCleanup",
			branch:    "feat/open",
			hasRemote: true,
			remoteSHA: "aaa1111",
			prs: []PullRequest{
				{Number: 10, State: "open", HeadRef: "feat/open", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
			},
			wantClean: false,
			wantSub:   "open PR #10",
		},
		{
			name:      "NoPR_Remote",
			branch:    "feat/no-pr",
			hasRemote: true,
			remoteSHA: "aaa1111",
			wantClean: false,
			wantSub:   "no PR on org/repo",
		},
		{
			name:      "NoPR_LocalOnly",
			branch:    "feat/wip",
			hasRemote: false,
			localSHA:  "aaa1111",
			wantClean: false,
			wantSub:   "local only (no PR)",
		},
		{
			name:      "MergedPR_MatchesRemoteSHA",
			branch:    "feat/merged",
			hasRemote: true,
			remoteSHA: "aaa1111",
			prs: []PullRequest{
				{Number: 2, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/merged", HeadSHA: "aaa1111", HeadRepoFullName: "USER/REPO"},
			},
			wantClean: true,
			wantSub:   "merged PR #2",
		},
		{
			name:      "MergedPR_MatchesLocalOnlyExactSHA",
			branch:    "feat/orphan",
			hasRemote: false,
			localSHA:  "aaa1111",
			prs: []PullRequest{
				{Number: 3, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/orphan", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
			},
			wantClean: true,
			wantSub:   "merged PR #3",
		},
		{
			name:      "MergedPR_RemoteHeadMoved",
			branch:    "feat/moved",
			hasRemote: true,
			remoteSHA: "bbb2222",
			prs: []PullRequest{
				{Number: 4, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/moved", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
			},
			wantClean: false,
			wantSub:   "remote head bbb2222 differs from merged PR #4 (aaa1111)",
		},
		{
			name:      "MergedPR_LocalOnlyHeadMoved",
			branch:    "feat/reused-local",
			hasRemote: false,
			localSHA:  "bbb2222",
			prs: []PullRequest{
				{Number: 4, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/reused-local", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
			},
			wantClean: false,
			wantSub:   "local head bbb2222 differs from merged PR #4 (aaa1111)",
		},
		{
			name:      "ClosedUnmergedPR",
			branch:    "feat/abandoned",
			hasRemote: true,
			remoteSHA: "aaa1111",
			prs: []PullRequest{
				{Number: 5, State: "closed", MergedAt: "", HeadRef: "feat/abandoned", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
			},
			wantClean: false,
			wantSub:   "closed without merging (PR #5)",
		},
		{
			name:      "ReusedBranch_OlderMergedNewerOpen",
			branch:    "feat/reused",
			hasRemote: true,
			remoteSHA: "aaa1111",
			prs: []PullRequest{
				{Number: 1, State: "closed", MergedAt: "2026-12-01T00:00:00Z", HeadRef: "feat/reused", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
				{Number: 12, State: "open", HeadRef: "feat/reused", HeadSHA: "bbb2222", HeadRepoFullName: "user/repo"},
			},
			wantClean: false,
			wantSub:   "open PR #12",
		},
		{
			name:      "ReusedBranch_OlderMergedNewerClosedSameSHA",
			branch:    "feat/reused-closed",
			hasRemote: true,
			remoteSHA: "aaa1111",
			prs: []PullRequest{
				{Number: 1, State: "closed", MergedAt: "2026-12-01T00:00:00Z", HeadRef: "feat/reused-closed", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
				{Number: 8, State: "closed", MergedAt: "", HeadRef: "feat/reused-closed", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
			},
			wantClean: false,
			wantSub:   "closed without merging (PR #8)",
		},
		{
			name:      "ReusedBranch_OlderClosedNewerMerged",
			branch:    "feat/retry",
			hasRemote: true,
			remoteSHA: "bbb2222",
			prs: []PullRequest{
				{Number: 1, State: "closed", MergedAt: "", HeadRef: "feat/retry", HeadSHA: "aaa1111", HeadRepoFullName: "user/repo"},
				{Number: 9, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/retry", HeadSHA: "bbb2222", HeadRepoFullName: "user/repo"},
			},
			wantClean: true,
			wantSub:   "merged PR #9",
		},
		{
			name:      "NonCrossRepoUpstreamPR_Ignored",
			branch:    "readme-fix",
			hasRemote: true,
			remoteSHA: "aaa1111",
			prs: []PullRequest{
				{Number: 5, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "readme-fix", HeadSHA: "aaa1111", HeadRepoFullName: "org/repo"},
			},
			wantClean: false,
			wantSub:   "no PR on org/repo",
		},
		{
			name:      "DeletedHeadRepoPR_Ignored",
			branch:    "old-branch",
			hasRemote: true,
			remoteSHA: "aaa1111",
			prs: []PullRequest{
				{Number: 6, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "old-branch", HeadSHA: "aaa1111", HeadRepoFullName: ""},
			},
			wantClean: false,
			wantSub:   "no PR on org/repo",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyBranch(tc.branch, fork, upstream, tc.hasRemote, tc.remoteSHA, tc.localSHA, tc.prs)
			if got.clean != tc.wantClean {
				t.Errorf("clean = %v, want %v (reason: %q)", got.clean, tc.wantClean, got.reason)
			}
			if !strings.Contains(got.reason, tc.wantSub) {
				t.Errorf("reason = %q, want substring %q", got.reason, tc.wantSub)
			}
		})
	}
}

// fakeGitHub is an in-memory GitHubClient backed by local bare git repos so
// SyncRepo tests exercise real git operations with zero network access.
type fakeGitHub struct {
	t                 *testing.T
	defaultBranches   map[string]string
	bareDirs          map[string]string // repo FullName -> local bare git dir
	protectedBranches map[string]bool   // "owner/repo:branch" -> true
	pulls             map[string][]PullRequest
	repoSyncErr       error
	deleteErr         map[string]error

	repoSyncCalls     []string
	deleteCalls       []string
	getBranchCalls    []string
	listBranchesCalls []string
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	return &fakeGitHub{
		t:                 t,
		defaultBranches:   make(map[string]string),
		bareDirs:          make(map[string]string),
		protectedBranches: make(map[string]bool),
		pulls:             make(map[string][]PullRequest),
		deleteErr:         make(map[string]error),
	}
}

func (f *fakeGitHub) DefaultBranch(_ context.Context, repo RepoSlug) (string, error) {
	if b, ok := f.defaultBranches[repo.FullName()]; ok {
		return b, nil
	}
	return "main", nil
}

func (f *fakeGitHub) GetBranch(_ context.Context, repo RepoSlug, branch string) (RemoteBranch, bool, error) {
	f.getBranchCalls = append(f.getBranchCalls, repo.FullName()+":"+branch)
	bareDir := f.bareDirs[repo.FullName()]
	if bareDir == "" {
		return RemoteBranch{}, false, nil
	}
	out, err := runGit(context.Background(), gitDefaultTimeout, bareDir, "", "rev-parse", "--verify", "refs/heads/"+branch)
	if err != nil {
		return RemoteBranch{}, false, nil
	}
	return RemoteBranch{
		Name:      branch,
		SHA:       out,
		Protected: f.protectedBranches[repo.FullName()+":"+branch],
	}, true, nil
}

func (f *fakeGitHub) ListBranches(_ context.Context, repo RepoSlug) ([]RemoteBranch, error) {
	f.listBranchesCalls = append(f.listBranchesCalls, repo.FullName())
	bareDir := f.bareDirs[repo.FullName()]
	if bareDir == "" {
		return nil, nil
	}
	refs, err := listLocalBranches(context.Background(), bareDir)
	if err != nil {
		return nil, err
	}
	var out []RemoteBranch
	for name, sha := range refs {
		out = append(out, RemoteBranch{
			Name:      name,
			SHA:       sha,
			Protected: f.protectedBranches[repo.FullName()+":"+name],
		})
	}
	return out, nil
}

func (f *fakeGitHub) ListPullsForHead(_ context.Context, prRepo RepoSlug, headOwner, branch string) ([]PullRequest, error) {
	key := prRepo.FullName() + "|" + headOwner + ":" + branch
	return f.pulls[key], nil
}

func (f *fakeGitHub) RepoSync(_ context.Context, fork, source RepoSlug, branch string) error {
	f.repoSyncCalls = append(f.repoSyncCalls, fork.FullName()+"<-"+source.FullName()+":"+branch)
	if f.repoSyncErr != nil {
		return f.repoSyncErr
	}
	forkBare := f.bareDirs[fork.FullName()]
	srcBare := f.bareDirs[source.FullName()]
	if forkBare != "" && srcBare != "" {
		testutil.RunGit(f.t, forkBare, "fetch", srcBare, "refs/heads/"+branch+":refs/heads/"+branch)
	}
	return nil
}

func (f *fakeGitHub) DeleteBranch(_ context.Context, repo RepoSlug, branch string) (bool, error) {
	f.deleteCalls = append(f.deleteCalls, repo.FullName()+":"+branch)
	if err := f.deleteErr[branch]; err != nil {
		return false, err
	}
	bareDir := f.bareDirs[repo.FullName()]
	if bareDir == "" {
		return true, nil
	}
	if _, err := runGit(context.Background(), gitDefaultTimeout, bareDir, "", "rev-parse", "--verify", "refs/heads/"+branch); err != nil {
		return true, nil
	}
	testutil.RunGit(f.t, bareDir, "update-ref", "-d", "refs/heads/"+branch)
	return false, nil
}

type forkFixture struct {
	repoDir      string
	upstreamBare string
	forkBare     string
	gh           *fakeGitHub
	mgr          *worktree.Manager
}

// setupForkSubdirFixture creates a local subdir-layout clone wired to two local
// bare repos (upstream and fork) via GIT_CONFIG_GLOBAL insteadOf mappings so
// remote.origin.url and remote.upstream.url hold realistic GitHub SSH URLs.
func setupForkSubdirFixture(t *testing.T) *forkFixture {
	t.Helper()
	tmp := t.TempDir()

	upstreamBare := filepath.Join(tmp, "upstream.bare")
	forkBare := filepath.Join(tmp, "fork.bare")
	repoDir := filepath.Join(tmp, "demo")
	globalCfg := filepath.Join(tmp, "gitconfig")

	// Write global gitconfig redirecting GitHub SSH URLs to local bare repos.
	cfgContent := "" +
		"[user]\n\tname = Test User\n\temail = test@example.com\n" +
		"[url \"" + upstreamBare + "\"]\n\tinsteadOf = git@github.com:example-org/demo.git\n" +
		"[url \"" + forkBare + "\"]\n\tinsteadOf = git@github.com:example-user/demo.git\n"
	if err := os.WriteFile(globalCfg, []byte(cfgContent), 0o644); err != nil {
		t.Fatalf("write global gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEMPLATE_DIR", "")

	// Seed upstream bare repo with initial commit on main.
	seed := testutil.SetupStandardClone(t, false)
	testutil.RunGit(t, tmp, "init", "--bare", "-b", "main", upstreamBare)
	testutil.RunGit(t, seed, "remote", "add", "upstream", upstreamBare)
	testutil.RunGit(t, seed, "push", "upstream", "main")

	// Fork starts identical to upstream.
	testutil.RunGit(t, tmp, "clone", "--bare", upstreamBare, forkBare)

	// Clone fork into repoDir via GitHub SSH URL (redirected by insteadOf).
	testutil.RunGit(t, tmp, "clone", "git@github.com:example-user/demo.git", repoDir)
	testutil.RunGit(t, repoDir, "remote", "add", "upstream", "git@github.com:example-org/demo.git")
	testutil.RunGit(t, repoDir, "fetch", "upstream")
	testutil.RunGit(t, repoDir, "branch", "--set-upstream-to=upstream/main", "main")

	mgr := worktree.NewManager("")
	if _, err := mgr.InitWithOptions(context.Background(), repoDir, worktree.InitOptions{Layout: worktree.LayoutSubdir}); err != nil {
		t.Fatalf("glen init subdir failed: %v", err)
	}

	gh := newFakeGitHub(t)
	gh.bareDirs["example-org/demo"] = upstreamBare
	gh.bareDirs["example-user/demo"] = forkBare

	return &forkFixture{
		repoDir:      repoDir,
		upstreamBare: upstreamBare,
		forkBare:     forkBare,
		gh:           gh,
		mgr:          worktree.NewManager(filepath.Join(repoDir, ".git")),
	}
}

func (fx *forkFixture) createBranchCommit(t *testing.T, branch, file, content string, pushToFork bool) (wtPath, sha string) {
	t.Helper()
	var err error
	wtPath, _, err = fx.mgr.CreateWorktree(context.Background(), branch, "main", "", "")
	if err != nil {
		t.Fatalf("CreateWorktree(%s): %v", branch, err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, file), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", file, err)
	}
	testutil.RunGit(t, wtPath, "add", file)
	testutil.RunGit(t, wtPath, "commit", "-m", "commit on "+branch)
	sha = testutil.RunGit(t, wtPath, "rev-parse", "HEAD")
	if pushToFork {
		testutil.RunGit(t, wtPath, "push", "-u", "origin", branch)
	}
	return wtPath, sha
}

func (fx *forkFixture) advanceUpstreamMain(t *testing.T, file, content string) string {
	t.Helper()
	tmpClone := filepath.Join(t.TempDir(), "up")
	testutil.RunGit(t, "", "clone", fx.upstreamBare, tmpClone)
	if err := os.WriteFile(filepath.Join(tmpClone, file), []byte(content), 0o644); err != nil {
		t.Fatalf("write upstream file: %v", err)
	}
	testutil.RunGit(t, tmpClone, "add", file)
	testutil.RunGit(t, tmpClone, "commit", "-m", "squash merge "+file)
	testutil.RunGit(t, tmpClone, "push", "origin", "main")
	return testutil.RunGit(t, tmpClone, "rev-parse", "HEAD")
}

func TestSyncRepo_ForkWorkflow_Subdir(t *testing.T) {
	fx := setupForkSubdirFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Merged fork branch + clean local worktree -> should delete fork & local worktree.
	wtMerged, shaMerged := fx.createBranchCommit(t, "feat/merged", "merged.txt", "ok\n", true)
	fx.gh.pulls["example-org/demo|example-user:feat/merged"] = []PullRequest{
		{Number: 2, State: "closed", MergedAt: "2026-12-10T10:00:00Z", HeadRef: "feat/merged", HeadSHA: shaMerged, HeadRepoFullName: "example-user/demo"},
	}

	// 2. Open PR -> keep both fork and local.
	wtOpen, shaOpen := fx.createBranchCommit(t, "docs/open", "open.txt", "wip\n", true)
	fx.gh.pulls["example-org/demo|example-user:docs/open"] = []PullRequest{
		{Number: 10, State: "open", HeadRef: "docs/open", HeadSHA: shaOpen, HeadRepoFullName: "example-user/demo"},
	}

	// 3. Closed unmerged PR -> keep both fork and local.
	wtClosed, shaClosed := fx.createBranchCommit(t, "fix/closed", "closed.txt", "no\n", true)
	fx.gh.pulls["example-org/demo|example-user:fix/closed"] = []PullRequest{
		{Number: 3, State: "closed", MergedAt: "", HeadRef: "fix/closed", HeadSHA: shaClosed, HeadRepoFullName: "example-user/demo"},
	}

	// 4. Fork branch with no PR -> keep.
	wtNoPR, _ := fx.createBranchCommit(t, "chore/no-pr", "nopr.txt", "x\n", true)

	// 5. Local-only WIP branch (never pushed) -> keep!
	wtLocalWIP, _ := fx.createBranchCommit(t, "feat/local-wip", "wip.txt", "draft\n", false)

	// 6. Local-only orphan branch (fork branch already deleted) at exact merged PR head -> remove local!
	wtOrphan, shaOrphan := fx.createBranchCommit(t, "feat/local-orphan", "orphan.txt", "done\n", false)
	fx.gh.pulls["example-org/demo|example-user:feat/local-orphan"] = []PullRequest{
		{Number: 1, State: "closed", MergedAt: "2026-12-09T10:00:00Z", HeadRef: "feat/local-orphan", HeadSHA: shaOrphan, HeadRepoFullName: "example-user/demo"},
	}

	// 7. Local-only branch whose local commit differs from older merged PR -> keep!
	wtOrphanMoved, shaOrphanBase := fx.createBranchCommit(t, "feat/local-orphan-moved", "m1.txt", "v1\n", false)
	if err := os.WriteFile(filepath.Join(wtOrphanMoved, "m2.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatalf("write m2.txt: %v", err)
	}
	testutil.RunGit(t, wtOrphanMoved, "add", "m2.txt")
	testutil.RunGit(t, wtOrphanMoved, "commit", "-m", "extra local commit")
	fx.gh.pulls["example-org/demo|example-user:feat/local-orphan-moved"] = []PullRequest{
		{Number: 4, State: "closed", MergedAt: "2026-12-09T10:00:00Z", HeadRef: "feat/local-orphan-moved", HeadSHA: shaOrphanBase, HeadRepoFullName: "example-user/demo"},
	}

	// 8. Remote-only merged branch (no local branch/worktree) -> delete fork branch.
	wtTmp, shaRemoteOnly := fx.createBranchCommit(t, "feat/remote-only", "ro.txt", "ro\n", true)
	if err := fx.mgr.RemoveFeatureWorktree(ctx, wtTmp, "feat/remote-only"); err != nil {
		t.Fatalf("remove temp wt: %v", err)
	}
	fx.gh.pulls["example-org/demo|example-user:feat/remote-only"] = []PullRequest{
		{Number: 5, State: "closed", MergedAt: "2026-12-10T12:00:00Z", HeadRef: "feat/remote-only", HeadSHA: shaRemoteOnly, HeadRepoFullName: "example-user/demo"},
	}

	// 9. Protected fork branch -> keep.
	wtProtected, shaProtected := fx.createBranchCommit(t, "release/v1", "rel.txt", "v1\n", true)
	fx.gh.protectedBranches["example-user/demo:release/v1"] = true
	fx.gh.pulls["example-org/demo|example-user:release/v1"] = []PullRequest{
		{Number: 6, State: "closed", MergedAt: "2026-12-10T12:00:00Z", HeadRef: "release/v1", HeadSHA: shaProtected, HeadRepoFullName: "example-user/demo"},
	}

	// Advance upstream/main with squash commit.
	upstreamNewSHA := fx.advanceUpstreamMain(t, "squashed.txt", "merged\n")

	report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
	if err != nil {
		t.Fatalf("SyncRepo failed: %v", err)
	}
	if report.HasErrors() {
		t.Fatalf("expected no errors, got report: %+v", report)
	}
	if report.Mode != ModeFork {
		t.Errorf("Mode = %q, want %q", report.Mode, ModeFork)
	}
	if report.LocalMain.Status != "fast_forwarded" || report.LocalMain.NewSHA != upstreamNewSHA {
		t.Errorf("LocalMain = %+v, want fast_forwarded to %s", report.LocalMain, upstreamNewSHA)
	}
	if report.ForkMain == nil || report.ForkMain.Status != "synced" {
		t.Errorf("ForkMain = %+v, want synced", report.ForkMain)
	}

	// Verify local main and fork main actually moved to upstreamNewSHA.
	if got := testutil.RunGit(t, fx.repoDir, "rev-parse", "main"); got != upstreamNewSHA {
		t.Errorf("local main = %s, want %s", got, upstreamNewSHA)
	}
	if got := testutil.RunGit(t, fx.forkBare, "rev-parse", "refs/heads/main"); got != upstreamNewSHA {
		t.Errorf("fork main = %s, want %s", got, upstreamNewSHA)
	}

	// Verify cleaned worktrees and branches are gone.
	for _, gone := range []string{wtMerged, wtOrphan} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("expected worktree %s to be removed, err=%v", gone, err)
		}
	}
	for _, goneBranch := range []string{"feat/merged", "feat/remote-only"} {
		if _, err := runGit(ctx, gitDefaultTimeout, fx.forkBare, "", "rev-parse", "--verify", "refs/heads/"+goneBranch); err == nil {
			t.Errorf("expected fork branch %s to be deleted", goneBranch)
		}
	}

	// Verify preserved worktrees still exist.
	for _, kept := range []string{wtOpen, wtClosed, wtNoPR, wtLocalWIP, wtOrphanMoved, wtProtected} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("expected worktree %s to be preserved, err=%v", kept, err)
		}
	}

	byBranch := make(map[string]BranchReport)
	for _, br := range report.Branches {
		byBranch[br.Branch] = br
	}
	if byBranch["feat/merged"].Outcome != OutcomeCleaned || !byBranch["feat/merged"].RemoteDeleted || !byBranch["feat/merged"].LocalRemoved {
		t.Errorf("feat/merged report = %+v", byBranch["feat/merged"])
	}
	if byBranch["feat/local-orphan"].Outcome != OutcomeCleaned || byBranch["feat/local-orphan"].RemoteDeleted || !byBranch["feat/local-orphan"].LocalRemoved {
		t.Errorf("feat/local-orphan report = %+v", byBranch["feat/local-orphan"])
	}
	if byBranch["feat/remote-only"].Outcome != OutcomeCleaned || !byBranch["feat/remote-only"].RemoteDeleted || byBranch["feat/remote-only"].LocalRemoved {
		t.Errorf("feat/remote-only report = %+v", byBranch["feat/remote-only"])
	}
	for _, name := range []string{"docs/open", "fix/closed", "chore/no-pr", "feat/local-wip", "feat/local-orphan-moved", "release/v1"} {
		if byBranch[name].Outcome != OutcomeKept {
			t.Errorf("%s outcome = %q, want %q (%+v)", name, byBranch[name].Outcome, OutcomeKept, byBranch[name])
		}
	}
}

func TestSyncRepo_LocalSafetyGuards(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("DirtyWorktreeModified", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wt, sha := fx.createBranchCommit(t, "feat/dirty", "f.txt", "v1\n", true)
		if err := os.WriteFile(filepath.Join(wt, "f.txt"), []byte("modified\n"), 0o644); err != nil {
			t.Fatalf("modify file: %v", err)
		}
		fx.gh.pulls["example-org/demo|example-user:feat/dirty"] = []PullRequest{
			{Number: 1, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/dirty", HeadSHA: sha, HeadRepoFullName: "example-user/demo"},
		}
		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if report.HasErrors() {
			t.Fatalf("expected partial preservation not to be a hard error: %+v", report)
		}
		if len(report.Branches) != 1 || report.Branches[0].Outcome != OutcomePartial || !report.Branches[0].RemoteDeleted || report.Branches[0].LocalRemoved {
			t.Fatalf("unexpected branch report: %+v", report.Branches)
		}
		if !strings.Contains(report.Branches[0].Reason, "dirty working tree") {
			t.Errorf("expected dirty working tree reason, got %q", report.Branches[0].Reason)
		}
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("expected dirty worktree %s to be preserved: %v", wt, err)
		}
	})

	t.Run("DirtyWorktreeUntracked", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wt, sha := fx.createBranchCommit(t, "feat/untracked", "f.txt", "v1\n", true)
		if err := os.WriteFile(filepath.Join(wt, "scratch.txt"), []byte("keep me\n"), 0o644); err != nil {
			t.Fatalf("write untracked: %v", err)
		}
		fx.gh.pulls["example-org/demo|example-user:feat/untracked"] = []PullRequest{
			{Number: 1, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/untracked", HeadSHA: sha, HeadRepoFullName: "example-user/demo"},
		}
		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if report.Branches[0].Outcome != OutcomePartial || report.Branches[0].LocalRemoved {
			t.Fatalf("expected local preserved on untracked file, got %+v", report.Branches[0])
		}
		if _, err := os.Stat(filepath.Join(wt, "scratch.txt")); err != nil {
			t.Errorf("untracked file should still exist: %v", err)
		}
	})

	t.Run("RebaseInProgress", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wt, sha := fx.createBranchCommit(t, "feat/rebasing", "f.txt", "v1\n", true)
		wtGitDir := testutil.RunGit(t, wt, "rev-parse", "--path-format=absolute", "--git-dir")
		if err := os.MkdirAll(filepath.Join(wtGitDir, "rebase-merge"), 0o755); err != nil {
			t.Fatalf("create rebase-merge: %v", err)
		}
		fx.gh.pulls["example-org/demo|example-user:feat/rebasing"] = []PullRequest{
			{Number: 1, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/rebasing", HeadSHA: sha, HeadRepoFullName: "example-user/demo"},
		}
		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if report.Branches[0].Outcome != OutcomePartial || !strings.Contains(report.Branches[0].Reason, "rebase in progress") {
			t.Fatalf("expected rebase-in-progress preservation, got %+v", report.Branches[0])
		}
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("worktree should be preserved during rebase: %v", err)
		}
	})

	t.Run("LockedWorktree", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wt, sha := fx.createBranchCommit(t, "feat/locked", "f.txt", "v1\n", true)
		testutil.RunGit(t, fx.repoDir, "worktree", "lock", wt)
		fx.gh.pulls["example-org/demo|example-user:feat/locked"] = []PullRequest{
			{Number: 1, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/locked", HeadSHA: sha, HeadRepoFullName: "example-user/demo"},
		}
		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if report.Branches[0].Outcome != OutcomePartial || !strings.Contains(report.Branches[0].Reason, "worktree is locked") {
			t.Fatalf("expected locked worktree preservation, got %+v", report.Branches[0])
		}
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("locked worktree should be preserved: %v", err)
		}
	})

	t.Run("CheckedOutInPrimaryDir", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		testutil.RunGit(t, fx.repoDir, "checkout", "-b", "feat/in-primary")
		if err := os.WriteFile(filepath.Join(fx.repoDir, "p.txt"), []byte("p\n"), 0o644); err != nil {
			t.Fatalf("write p.txt: %v", err)
		}
		testutil.RunGit(t, fx.repoDir, "add", "p.txt")
		testutil.RunGit(t, fx.repoDir, "commit", "-m", "commit in primary")
		sha := testutil.RunGit(t, fx.repoDir, "rev-parse", "HEAD")
		testutil.RunGit(t, fx.repoDir, "push", "-u", "origin", "feat/in-primary")

		upstreamNewSHA := fx.advanceUpstreamMain(t, "up.txt", "up\n")
		fx.gh.pulls["example-org/demo|example-user:feat/in-primary"] = []PullRequest{
			{Number: 1, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/in-primary", HeadSHA: sha, HeadRepoFullName: "example-user/demo"},
		}

		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		// Even though main isn't checked out, refs/heads/main should still fast-forward via update-ref.
		if report.LocalMain.Status != "fast_forwarded" || testutil.RunGit(t, fx.repoDir, "rev-parse", "refs/heads/main") != upstreamNewSHA {
			t.Errorf("expected non-checked-out main to fast-forward via update-ref: %+v", report.LocalMain)
		}
		if report.Branches[0].Outcome != OutcomePartial || !strings.Contains(report.Branches[0].Reason, "primary repository directory") {
			t.Fatalf("expected primary-dir guard, got %+v", report.Branches[0])
		}
		if _, err := os.Stat(fx.repoDir); err != nil {
			t.Fatalf("primary repo directory must never be removed: %v", err)
		}
	})

	t.Run("LocalAheadOfPRHead", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wt, shaPR := fx.createBranchCommit(t, "feat/ahead", "f1.txt", "v1\n", true)
		// Add an unpushed local commit on top of the merged PR head.
		if err := os.WriteFile(filepath.Join(wt, "f2.txt"), []byte("unpushed\n"), 0o644); err != nil {
			t.Fatalf("write f2.txt: %v", err)
		}
		testutil.RunGit(t, wt, "add", "f2.txt")
		testutil.RunGit(t, wt, "commit", "-m", "unpushed local follow-up")

		fx.gh.pulls["example-org/demo|example-user:feat/ahead"] = []PullRequest{
			{Number: 1, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/ahead", HeadSHA: shaPR, HeadRepoFullName: "example-user/demo"},
		}
		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if report.Branches[0].Outcome != OutcomePartial || !strings.Contains(report.Branches[0].Reason, "commits beyond merged PR head") {
			t.Fatalf("expected local-ahead guard, got %+v", report.Branches[0])
		}
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("worktree with unpushed commits should be preserved: %v", err)
		}
	})

	t.Run("LocalBehindMaintainerCommit_CleanedSafely", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wt, _ := fx.createBranchCommit(t, "feat/maintainer-edit", "f1.txt", "v1\n", true)

		// Simulate a maintainer pushing a formatting commit directly to the fork PR branch
		// from another clone so the local repo does not yet have that commit object.
		otherClone := filepath.Join(t.TempDir(), "maintainer")
		testutil.RunGit(t, "", "clone", "-b", "feat/maintainer-edit", fx.forkBare, otherClone)
		if err := os.WriteFile(filepath.Join(otherClone, "fmt.txt"), []byte("gofmt\n"), 0o644); err != nil {
			t.Fatalf("write fmt.txt: %v", err)
		}
		testutil.RunGit(t, otherClone, "add", "fmt.txt")
		testutil.RunGit(t, otherClone, "commit", "-m", "maintainer formatting commit")
		testutil.RunGit(t, otherClone, "push", "origin", "feat/maintainer-edit")
		maintainerSHA := testutil.RunGit(t, otherClone, "rev-parse", "HEAD")

		fx.gh.pulls["example-org/demo|example-user:feat/maintainer-edit"] = []PullRequest{
			{Number: 7, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/maintainer-edit", HeadSHA: maintainerSHA, HeadRepoFullName: "example-user/demo"},
		}

		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if report.Branches[0].Outcome != OutcomeCleaned || !report.Branches[0].RemoteDeleted || !report.Branches[0].LocalRemoved {
			t.Fatalf("expected local behind maintainer commit to be cleaned after pre-delete fetch, got %+v", report.Branches[0])
		}
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Errorf("expected worktree %s to be removed", wt)
		}
	})
}

func TestSyncRepo_DivergedDefaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("DivergedLocalMain_RefusedAndContinuesBranches", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wtMerged, shaMerged := fx.createBranchCommit(t, "feat/merged", "m.txt", "m\n", true)
		fx.gh.pulls["example-org/demo|example-user:feat/merged"] = []PullRequest{
			{Number: 2, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/merged", HeadSHA: shaMerged, HeadRepoFullName: "example-user/demo"},
		}

		// Diverge local main and upstream main.
		if err := os.WriteFile(filepath.Join(fx.repoDir, "local-only.txt"), []byte("local\n"), 0o644); err != nil {
			t.Fatalf("write local-only: %v", err)
		}
		testutil.RunGit(t, fx.repoDir, "add", "local-only.txt")
		testutil.RunGit(t, fx.repoDir, "commit", "-m", "local main commit")
		localMainBefore := testutil.RunGit(t, fx.repoDir, "rev-parse", "main")
		fx.advanceUpstreamMain(t, "up.txt", "up\n")

		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if !report.HasErrors() || report.LocalMain.Status != "error" || !strings.Contains(report.LocalMain.Detail, "diverged") {
			t.Fatalf("expected diverged local main error, got %+v", report.LocalMain)
		}
		if got := testutil.RunGit(t, fx.repoDir, "rev-parse", "main"); got != localMainBefore {
			t.Errorf("local main was modified (%s != %s); must never force-reset", got, localMainBefore)
		}
		if _, err := os.Stat(wtMerged); !os.IsNotExist(err) {
			t.Errorf("expected merged branch cleanup to still run despite diverged local main")
		}
	})

	t.Run("DivergedForkMain_RefusedWithoutForceAndContinues", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wtMerged, shaMerged := fx.createBranchCommit(t, "feat/merged", "m.txt", "m\n", true)
		fx.gh.pulls["example-org/demo|example-user:feat/merged"] = []PullRequest{
			{Number: 2, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/merged", HeadSHA: shaMerged, HeadRepoFullName: "example-user/demo"},
		}
		fx.advanceUpstreamMain(t, "up.txt", "up\n")
		fx.gh.repoSyncErr = errors.New("can't sync because there are new commits on destination; use --force")

		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if !report.HasErrors() || report.ForkMain == nil || report.ForkMain.Status != "error" {
			t.Fatalf("expected fork sync error, got %+v", report.ForkMain)
		}
		if report.LocalMain.Status != "fast_forwarded" {
			t.Errorf("expected local main to still fast-forward, got %+v", report.LocalMain)
		}
		if _, err := os.Stat(wtMerged); !os.IsNotExist(err) {
			t.Errorf("expected merged branch cleanup to still run despite diverged fork main")
		}
	})
	t.Run("DirtyLocalMain_SkippedAndContinuesBranches", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wtMerged, shaMerged := fx.createBranchCommit(t, "feat/merged", "m.txt", "m\n", true)
		fx.gh.pulls["example-org/demo|example-user:feat/merged"] = []PullRequest{
			{Number: 2, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/merged", HeadSHA: shaMerged, HeadRepoFullName: "example-user/demo"},
		}
		if err := os.WriteFile(filepath.Join(fx.repoDir, "README.md"), []byte("uncommitted edit\n"), 0o644); err != nil {
			t.Fatalf("dirty local main: %v", err)
		}
		mainBefore := testutil.RunGit(t, fx.repoDir, "rev-parse", "main")
		fx.advanceUpstreamMain(t, "up.txt", "up\n")

		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if report.HasErrors() {
			t.Fatalf("dirty local main skip should not be a hard error: %+v", report)
		}
		if report.LocalMain.Status != "skipped" || !strings.Contains(report.LocalMain.Detail, "dirty working tree") {
			t.Fatalf("expected skipped dirty local main, got %+v", report.LocalMain)
		}
		if got := testutil.RunGit(t, fx.repoDir, "rev-parse", "main"); got != mainBefore {
			t.Errorf("dirty local main should not be fast-forwarded")
		}
		if _, err := os.Stat(wtMerged); !os.IsNotExist(err) {
			t.Errorf("expected merged branch cleanup to still run despite dirty local main")
		}
	})

	t.Run("RemoteDeleteFailure_PreservesLocal", func(t *testing.T) {
		fx := setupForkSubdirFixture(t)
		wtMerged, shaMerged := fx.createBranchCommit(t, "feat/delete-fails", "m.txt", "m\n", true)
		fx.gh.pulls["example-org/demo|example-user:feat/delete-fails"] = []PullRequest{
			{Number: 2, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/delete-fails", HeadSHA: shaMerged, HeadRepoFullName: "example-user/demo"},
		}
		fx.gh.deleteErr["feat/delete-fails"] = errors.New("HTTP 500")

		report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
		if err != nil {
			t.Fatalf("SyncRepo: %v", err)
		}
		if !report.HasErrors() || len(report.Branches) != 1 || report.Branches[0].Outcome != OutcomeError {
			t.Fatalf("expected branch error on failed remote delete, got %+v", report.Branches)
		}
		if _, err := os.Stat(wtMerged); err != nil {
			t.Errorf("local worktree must be preserved when remote delete fails: %v", err)
		}
	})
}

func TestSyncRepo_SingleRemote_Bare(t *testing.T) {
	tmp := t.TempDir()
	originBare := filepath.Join(tmp, "origin.bare")
	wsRoot := filepath.Join(tmp, "project")
	globalCfg := filepath.Join(tmp, "gitconfig")

	cfgContent := "" +
		"[user]\n\tname = Test User\n\temail = test@example.com\n" +
		"[url \"" + originBare + "\"]\n\tinsteadOf = git@github.com:example-org/project.git\n"
	if err := os.WriteFile(globalCfg, []byte(cfgContent), 0o644); err != nil {
		t.Fatalf("write global gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEMPLATE_DIR", "")

	// Seed origin bare repo.
	seed := testutil.SetupStandardClone(t, false)
	testutil.RunGit(t, tmp, "init", "--bare", "-b", "main", originBare)
	testutil.RunGit(t, seed, "remote", "add", "origin", originBare)
	testutil.RunGit(t, seed, "push", "origin", "main")

	// Also add an unrelated teammate branch on origin only (not checked out locally).
	testutil.RunGit(t, seed, "checkout", "-b", "teammate/merged-feature")
	if err := os.WriteFile(filepath.Join(seed, "alice.txt"), []byte("alice\n"), 0o644); err != nil {
		t.Fatalf("write alice.txt: %v", err)
	}
	testutil.RunGit(t, seed, "add", "alice.txt")
	testutil.RunGit(t, seed, "commit", "-m", "teammate commit")
	teammateSHA := testutil.RunGit(t, seed, "rev-parse", "HEAD")
	testutil.RunGit(t, seed, "push", "origin", "teammate/merged-feature")

	// Initialize bare glen workspace from GitHub SSH URL (redirected via insteadOf).
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	testutil.RunGit(t, tmp, "clone", "git@github.com:example-org/project.git", wsRoot)
	if _, err := worktree.NewManager("").InitWithOptions(ctx, wsRoot, worktree.InitOptions{Layout: worktree.LayoutBare}); err != nil {
		t.Fatalf("glen init --layout=bare: %v", err)
	}

	mgr := worktree.NewManager(filepath.Join(wsRoot, ".bare"))
	gh := newFakeGitHub(t)
	gh.bareDirs["example-org/project"] = originBare
	gh.pulls["example-org/project|example-org:teammate/merged-feature"] = []PullRequest{
		{Number: 99, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "teammate/merged-feature", HeadSHA: teammateSHA, HeadRepoFullName: "example-org/project"},
	}

	// Local branch 1: merged PR where GitHub already deleted remote branch (delete_branch_on_merge).
	wtDeletedOnRemote, _, err := mgr.CreateWorktree(ctx, "feat/auto-deleted", "main", "", "")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDeletedOnRemote, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	testutil.RunGit(t, wtDeletedOnRemote, "add", "a.txt")
	testutil.RunGit(t, wtDeletedOnRemote, "commit", "-m", "feat a")
	shaA := testutil.RunGit(t, wtDeletedOnRemote, "rev-parse", "HEAD")
	gh.pulls["example-org/project|example-org:feat/auto-deleted"] = []PullRequest{
		{Number: 11, State: "closed", MergedAt: "2026-12-10T10:00:00Z", HeadRef: "feat/auto-deleted", HeadSHA: shaA, HeadRepoFullName: "example-org/project"},
	}

	// Local branch 2: merged PR where remote branch still lingers on origin.
	wtStillOnRemote, _, err := mgr.CreateWorktree(ctx, "feat/lingering-origin", "main", "", "")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtStillOnRemote, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}
	testutil.RunGit(t, wtStillOnRemote, "add", "b.txt")
	testutil.RunGit(t, wtStillOnRemote, "commit", "-m", "feat b")
	shaB := testutil.RunGit(t, wtStillOnRemote, "rev-parse", "HEAD")
	testutil.RunGit(t, wtStillOnRemote, "push", "-u", "origin", "feat/lingering-origin")
	gh.pulls["example-org/project|example-org:feat/lingering-origin"] = []PullRequest{
		{Number: 12, State: "closed", MergedAt: "2026-12-10T11:00:00Z", HeadRef: "feat/lingering-origin", HeadSHA: shaB, HeadRepoFullName: "example-org/project"},
	}

	// Local branch 3: unpushed WIP branch -> must stay untouched!
	wtWIP, _, err := mgr.CreateWorktree(ctx, "feat/unpushed-wip", "main", "", "")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	// Advance origin/main with squash commit.
	testutil.RunGit(t, seed, "checkout", "main")
	if err := os.WriteFile(filepath.Join(seed, "squashed.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatalf("write squashed: %v", err)
	}
	testutil.RunGit(t, seed, "add", "squashed.txt")
	testutil.RunGit(t, seed, "commit", "-m", "squash commit")
	testutil.RunGit(t, seed, "push", "origin", "main")
	newMainSHA := testutil.RunGit(t, seed, "rev-parse", "HEAD")

	report, err := SyncRepo(ctx, Options{Dir: wsRoot, GitHub: gh})
	if err != nil {
		t.Fatalf("SyncRepo: %v", err)
	}
	if report.HasErrors() {
		t.Fatalf("unexpected errors: %+v", report)
	}
	if report.Mode != ModeSingleRemote {
		t.Errorf("Mode = %q, want %q", report.Mode, ModeSingleRemote)
	}
	if report.ForkMain != nil || len(gh.repoSyncCalls) != 0 {
		t.Errorf("expected no fork sync in single-remote mode, got ForkMain=%+v calls=%v", report.ForkMain, gh.repoSyncCalls)
	}
	if report.LocalMain.Status != "fast_forwarded" || testutil.RunGit(t, filepath.Join(wsRoot, "main"), "rev-parse", "HEAD") != newMainSHA {
		t.Errorf("expected bare main worktree to fast-forward to %s, got %+v", newMainSHA, report.LocalMain)
	}

	// Both our merged worktrees should be removed; lingering remote branch deleted.
	if _, err := os.Stat(wtDeletedOnRemote); !os.IsNotExist(err) {
		t.Errorf("expected %s to be removed", wtDeletedOnRemote)
	}
	if _, err := os.Stat(wtStillOnRemote); !os.IsNotExist(err) {
		t.Errorf("expected %s to be removed", wtStillOnRemote)
	}
	if _, err := runGit(ctx, gitDefaultTimeout, originBare, "", "rev-parse", "--verify", "refs/heads/feat/lingering-origin"); err == nil {
		t.Errorf("expected feat/lingering-origin to be deleted on origin")
	}

	// WIP worktree AND teammate's remote-only branch must remain untouched!
	if _, err := os.Stat(wtWIP); err != nil {
		t.Errorf("expected unpushed WIP worktree to be preserved: %v", err)
	}
	if _, err := runGit(ctx, gitDefaultTimeout, originBare, "", "rev-parse", "--verify", "refs/heads/teammate/merged-feature"); err != nil {
		t.Errorf("teammate's remote-only branch must NEVER be touched in single-remote mode: %v", err)
	}
	if len(gh.listBranchesCalls) != 0 {
		t.Errorf("expected single-remote mode not to list all origin branches, got calls=%v", gh.listBranchesCalls)
	}
}

func TestSyncRepo_DryRun(t *testing.T) {
	fx := setupForkSubdirFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	mainBefore := testutil.RunGit(t, fx.repoDir, "rev-parse", "main")
	wtClean, shaClean := fx.createBranchCommit(t, "feat/clean-merged", "c.txt", "c\n", true)
	wtDirty, shaDirty := fx.createBranchCommit(t, "feat/dirty-merged", "d.txt", "d\n", true)
	if err := os.WriteFile(filepath.Join(wtDirty, "d.txt"), []byte("edited\n"), 0o644); err != nil {
		t.Fatalf("modify dirty wt: %v", err)
	}

	fx.gh.pulls["example-org/demo|example-user:feat/clean-merged"] = []PullRequest{
		{Number: 1, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/clean-merged", HeadSHA: shaClean, HeadRepoFullName: "example-user/demo"},
	}
	fx.gh.pulls["example-org/demo|example-user:feat/dirty-merged"] = []PullRequest{
		{Number: 2, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/dirty-merged", HeadSHA: shaDirty, HeadRepoFullName: "example-user/demo"},
	}
	fx.advanceUpstreamMain(t, "up.txt", "up\n")

	report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, DryRun: true, GitHub: fx.gh})
	if err != nil {
		t.Fatalf("SyncRepo dry-run: %v", err)
	}
	if !report.DryRun || report.HasErrors() {
		t.Fatalf("unexpected dry-run report: %+v", report)
	}
	if report.LocalMain.Status != "would_fast_forward" {
		t.Errorf("LocalMain.Status = %q, want would_fast_forward", report.LocalMain.Status)
	}
	if report.ForkMain == nil || report.ForkMain.Status != "would_sync" {
		t.Errorf("ForkMain = %+v, want would_sync", report.ForkMain)
	}

	// Verify zero side effects!
	if len(fx.gh.repoSyncCalls) != 0 || len(fx.gh.deleteCalls) != 0 {
		t.Errorf("dry-run must not mutate GitHub: repoSync=%v delete=%v", fx.gh.repoSyncCalls, fx.gh.deleteCalls)
	}
	if got := testutil.RunGit(t, fx.repoDir, "rev-parse", "main"); got != mainBefore {
		t.Errorf("dry-run mutated local main: %s != %s", got, mainBefore)
	}
	if _, err := os.Stat(wtClean); err != nil {
		t.Errorf("dry-run must not remove %s: %v", wtClean, err)
	}
	if _, err := os.Stat(wtDirty); err != nil {
		t.Errorf("dry-run must not remove %s: %v", wtDirty, err)
	}

	byBranch := make(map[string]BranchReport)
	for _, br := range report.Branches {
		byBranch[br.Branch] = br
	}
	if byBranch["feat/clean-merged"].Outcome != OutcomeWouldClean {
		t.Errorf("feat/clean-merged = %+v, want would_clean", byBranch["feat/clean-merged"])
	}
	if byBranch["feat/dirty-merged"].Outcome != OutcomeWouldPartial {
		t.Errorf("feat/dirty-merged = %+v, want would_partial", byBranch["feat/dirty-merged"])
	}
}

func TestSyncRepo_LocalBranchWithoutWorktree(t *testing.T) {
	fx := setupForkSubdirFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Create a branch, push it, then remove its worktree while keeping the local branch.
	wt, shaMerged := fx.createBranchCommit(t, "feat/branch-only", "bo.txt", "bo\n", true)
	if err := fx.mgr.RemoveFeatureWorktree(ctx, wt, ""); err != nil {
		t.Fatalf("remove worktree keep branch: %v", err)
	}
	fx.gh.pulls["example-org/demo|example-user:feat/branch-only"] = []PullRequest{
		{Number: 15, State: "closed", MergedAt: "2026-12-10T00:00:00Z", HeadRef: "feat/branch-only", HeadSHA: shaMerged, HeadRepoFullName: "example-user/demo"},
	}

	// Plain local-only WIP branch without worktree -> must stay untouched.
	testutil.RunGit(t, fx.repoDir, "branch", "feat/plain-wip", "main")

	report, err := SyncRepo(ctx, Options{Dir: fx.repoDir, GitHub: fx.gh})
	if err != nil {
		t.Fatalf("SyncRepo: %v", err)
	}
	if report.HasErrors() {
		t.Fatalf("unexpected errors: %+v", report)
	}
	if _, err := runGit(ctx, gitDefaultTimeout, fx.repoDir, "", "rev-parse", "--verify", "refs/heads/feat/branch-only"); err == nil {
		t.Errorf("expected local branch feat/branch-only to be deleted")
	}
	if _, err := runGit(ctx, gitDefaultTimeout, fx.repoDir, "", "rev-parse", "--verify", "refs/heads/feat/plain-wip"); err != nil {
		t.Errorf("expected unpushed local branch feat/plain-wip to be preserved: %v", err)
	}
}

func TestSyncRepo_ReftableSubdir(t *testing.T) {
	tmp := t.TempDir()
	probe := filepath.Join(tmp, "probe")
	if _, err := runGit(context.Background(), gitDefaultTimeout, "", tmp, "init", "--ref-format=reftable", probe); err != nil {
		t.Skipf("local git does not support --ref-format=reftable: %v", err)
	}

	upstreamBare := filepath.Join(tmp, "upstream.bare")
	forkBare := filepath.Join(tmp, "fork.bare")
	repoDir := filepath.Join(tmp, "demo-reftable")
	globalCfg := filepath.Join(tmp, "gitconfig")

	cfgContent := "" +
		"[user]\n\tname = Test User\n\temail = test@example.com\n" +
		"[url \"" + upstreamBare + "\"]\n\tinsteadOf = git@github.com:example-org/demo-reftable.git\n" +
		"[url \"" + forkBare + "\"]\n\tinsteadOf = git@github.com:example-user/demo-reftable.git\n"
	if err := os.WriteFile(globalCfg, []byte(cfgContent), 0o644); err != nil {
		t.Fatalf("write global gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEMPLATE_DIR", "")

	seed := testutil.SetupStandardClone(t, false)
	testutil.RunGit(t, tmp, "init", "--bare", "-b", "main", upstreamBare)
	testutil.RunGit(t, seed, "remote", "add", "upstream", upstreamBare)
	testutil.RunGit(t, seed, "push", "upstream", "main")
	testutil.RunGit(t, tmp, "clone", "--bare", upstreamBare, forkBare)

	testutil.RunGit(t, tmp, "clone", "--ref-format=reftable", "git@github.com:example-user/demo-reftable.git", repoDir)
	testutil.RunGit(t, repoDir, "remote", "add", "upstream", "git@github.com:example-org/demo-reftable.git")
	testutil.RunGit(t, repoDir, "fetch", "upstream")
	testutil.RunGit(t, repoDir, "branch", "--set-upstream-to=upstream/main", "main")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := worktree.NewManager("").InitWithOptions(ctx, repoDir, worktree.InitOptions{Layout: worktree.LayoutSubdir}); err != nil {
		t.Fatalf("glen init subdir (reftable): %v", err)
	}

	mgr := worktree.NewManager(filepath.Join(repoDir, ".git"))
	wt, _, err := mgr.CreateWorktree(ctx, "docs/reftable", "main", "", "")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "doc.md"), []byte("# Doc\n"), 0o644); err != nil {
		t.Fatalf("write doc.md: %v", err)
	}
	testutil.RunGit(t, wt, "add", "doc.md")
	testutil.RunGit(t, wt, "commit", "-m", "docs commit")
	sha := testutil.RunGit(t, wt, "rev-parse", "HEAD")
	testutil.RunGit(t, wt, "push", "-u", "origin", "docs/reftable")

	// Advance upstream main.
	if err := os.WriteFile(filepath.Join(seed, "doc.md"), []byte("# Doc\n"), 0o644); err != nil {
		t.Fatalf("write upstream doc.md: %v", err)
	}
	testutil.RunGit(t, seed, "add", "doc.md")
	testutil.RunGit(t, seed, "commit", "-m", "squash docs")
	testutil.RunGit(t, seed, "push", "upstream", "main")
	newUpstreamSHA := testutil.RunGit(t, seed, "rev-parse", "HEAD")

	gh := newFakeGitHub(t)
	gh.bareDirs["example-org/demo-reftable"] = upstreamBare
	gh.bareDirs["example-user/demo-reftable"] = forkBare
	gh.pulls["example-org/demo-reftable|example-user:docs/reftable"] = []PullRequest{
		{Number: 1, State: "closed", MergedAt: "2026-12-11T00:00:00Z", HeadRef: "docs/reftable", HeadSHA: sha, HeadRepoFullName: "example-user/demo-reftable"},
	}

	report, err := SyncRepo(ctx, Options{Dir: repoDir, GitHub: gh})
	if err != nil {
		t.Fatalf("SyncRepo (reftable): %v", err)
	}
	if report.HasErrors() {
		t.Fatalf("unexpected errors: %+v", report)
	}
	if got := testutil.RunGit(t, repoDir, "rev-parse", "main"); got != newUpstreamSHA {
		t.Errorf("reftable local main = %s, want %s", got, newUpstreamSHA)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("expected reftable worktree %s to be removed", wt)
	}
}
