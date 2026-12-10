package gitcfg_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"git-glen/internal/gitcfg"
	"git-glen/internal/testutil"
)

func TestDiscoverAndLoad_ThreeStateDetection(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	t.Run("ImplicitBareWorkspace", func(t *testing.T) {
		rootDir, bareDir, mainDir := testutil.SetupPureBareWorkspace(t)
		wtDir := testutil.CreateFeatureWorktreeInWorkspace(t, bareDir, "feat-auth", "feat/auth")

		repoRoot, ok := gitcfg.Discover(rootDir)
		if !ok {
			t.Fatalf("Discover(rootDir) = false")
		}
		if !repoRoot.IsBareRoot || repoRoot.BaseDir != rootDir || repoRoot.CommonDir != bareDir {
			t.Errorf("unexpected repoRoot: %+v", repoRoot)
		}
		cfg := gitcfg.Load(repoRoot)
		if cfg.State != gitcfg.StateImplicitBare || !cfg.Initialized || cfg.Layout != gitcfg.LayoutBare {
			t.Errorf("unexpected implicit bare config: %+v", cfg)
		}
		if !cfg.ProtectMain || !cfg.AutoIsolate || cfg.DefaultBranch != "main" {
			t.Errorf("unexpected implicit bare flags: %+v", cfg)
		}

		repoMain, ok := gitcfg.Discover(filepath.Join(mainDir, "README.md"))
		if !ok {
			t.Fatalf("Discover(main/README.md) = false")
		}
		if !repoMain.IsLinkedWorktree || repoMain.CheckoutDir != mainDir || repoMain.CommonDir != bareDir || repoMain.BaseDir != rootDir {
			t.Errorf("unexpected repoMain: %+v", repoMain)
		}

		repoWT, ok := gitcfg.Discover(filepath.Join(wtDir, "nonexistent", "new.go"))
		if !ok {
			t.Fatalf("Discover(nonexistent leaf in worktree) = false")
		}
		if !repoWT.IsLinkedWorktree || repoWT.CheckoutDir != wtDir || repoWT.CommonDir != bareDir {
			t.Errorf("unexpected repoWT: %+v", repoWT)
		}
	})

	t.Run("UninitializedStandardClone", func(t *testing.T) {
		cloneDir := testutil.SetupStandardClone(t, false)

		repo, ok := gitcfg.Discover(filepath.Join(cloneDir, "src", "app.go"))
		if !ok {
			t.Fatalf("Discover(cloneDir) = false")
		}
		if repo.IsBareRoot || repo.IsLinkedWorktree || repo.BaseDir != cloneDir || repo.CheckoutDir != cloneDir {
			t.Errorf("unexpected standard clone repo: %+v", repo)
		}

		cfg := gitcfg.Load(repo)
		if cfg.State != gitcfg.StateUninitialized || cfg.Initialized || cfg.Layout != "" {
			t.Errorf("expected uninitialized state, got %+v", cfg)
		}
		if cfg.ProtectMain || cfg.AutoIsolate {
			t.Errorf("expected ProtectMain=false and AutoIsolate=false on uninitialized clone, got %+v", cfg)
		}
	})

	t.Run("ConfiguredSubdirAndNestedLinkedWorktree", func(t *testing.T) {
		cloneDir := testutil.SetupStandardClone(t, false)
		testutil.RunGit(t, cloneDir, "config", "glen.layout", "subdir")
		testutil.RunGit(t, cloneDir, "config", "glen.worktreesDir", ".worktrees")

		wtDir := filepath.Join(cloneDir, ".worktrees", "feat", "nested")
		if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		testutil.RunGit(t, cloneDir, "worktree", "add", wtDir, "-b", "feat/nested", "main")

		// Root checkout hits .git directory
		rootRepo, ok := gitcfg.Discover(filepath.Join(cloneDir, "README.md"))
		if !ok {
			t.Fatalf("Discover(root README) = false")
		}
		if rootRepo.IsLinkedWorktree || rootRepo.CheckoutDir != cloneDir || rootRepo.CommonDir != filepath.Join(cloneDir, ".git") {
			t.Errorf("unexpected rootRepo: %+v", rootRepo)
		}
		cfg := gitcfg.Load(rootRepo)
		if cfg.State != gitcfg.StateConfigured || !cfg.Initialized || cfg.Layout != gitcfg.LayoutSubdir {
			t.Errorf("unexpected configured subdir cfg: %+v", cfg)
		}
		if !cfg.ProtectMain || !cfg.AutoIsolate {
			t.Errorf("expected ProtectMain=true and AutoIsolate=true on initialized subdir, got %+v", cfg)
		}

		// Nested .worktrees/feat/nested hits its own .git pointer file first
		wtRepo, ok := gitcfg.Discover(filepath.Join(wtDir, "pkg", "new_file.go"))
		if !ok {
			t.Fatalf("Discover(nested worktree file) = false")
		}
		if !wtRepo.IsLinkedWorktree || wtRepo.CheckoutDir != wtDir || wtRepo.BaseDir != cloneDir || wtRepo.CommonDir != filepath.Join(cloneDir, ".git") {
			t.Errorf("unexpected wtRepo: %+v", wtRepo)
		}
		if b, ok := gitcfg.ReadHeadBranch(wtRepo.GitDir); !ok || b != "feat/nested" {
			t.Errorf("ReadHeadBranch(wtRepo.GitDir) = (%q, %v), want ('feat/nested', true)", b, ok)
		}
	})
}

func TestLoad_DefaultLayoutSubdir(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	if got := gitcfg.LoadGlobal().DefaultLayout; got != gitcfg.LayoutSubdir {
		t.Errorf("LoadGlobal().DefaultLayout = %q, want %q", got, gitcfg.LayoutSubdir)
	}

	cloneDir := testutil.SetupStandardClone(t, false)
	repo, ok := gitcfg.Discover(cloneDir)
	if !ok {
		t.Fatalf("Discover(%s) = false", cloneDir)
	}
	cfg := gitcfg.Load(repo)
	if cfg.DefaultLayout != gitcfg.LayoutSubdir || cfg.State != gitcfg.StateUninitialized || cfg.Layout != "" {
		t.Errorf("Load(uninitialized clone) = %+v, want DefaultLayout %q, uninitialized, empty Layout", cfg, gitcfg.LayoutSubdir)
	}

	// The built-in default never relabels an existing bare workspace.
	rootDir, _, _ := testutil.SetupPureBareWorkspace(t)
	bareRepo, ok := gitcfg.Discover(rootDir)
	if !ok {
		t.Fatalf("Discover(%s) = false", rootDir)
	}
	if got := gitcfg.Load(bareRepo).Layout; got != gitcfg.LayoutBare {
		t.Errorf("Load(bare workspace).Layout = %q, want %q", got, gitcfg.LayoutBare)
	}
}

func TestLoad_GlobalAndRepoPrecedence(t *testing.T) {
	globalCfg := filepath.Join(t.TempDir(), "gitconfig")
	content := `
# Global glen preferences
[glen]
	defaultLayout = bare ; inline comment
	autoIsolate = true
	readOnlyAgents = "alpha, beta" gamma
`
	if err := os.WriteFile(globalCfg, []byte(content), 0o644); err != nil {
		t.Fatalf("write global config: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)

	cloneDir := testutil.SetupStandardClone(t, false)
	repo, ok := gitcfg.Discover(cloneDir)
	if !ok {
		t.Fatalf("Discover failed")
	}

	// Uninitialized repo inherits global autoIsolate=true and defaultLayout=bare
	// (overriding the built-in subdir default), while remaining
	// StateUninitialized with ProtectMain=false.
	cfg := gitcfg.Load(repo)
	if cfg.State != gitcfg.StateUninitialized || cfg.Initialized {
		t.Errorf("global config must not mark uninitialized repo as initialized: %+v", cfg)
	}
	if cfg.DefaultLayout != gitcfg.LayoutBare || !cfg.AutoIsolate || cfg.ProtectMain {
		t.Errorf("unexpected global inheritance on uninitialized clone: %+v", cfg)
	}
	if len(cfg.ReadOnlyAgents) != 3 {
		t.Errorf("ReadOnlyAgents = %v, want 3 items", cfg.ReadOnlyAgents)
	}

	// Repo-level override wins over global
	testutil.RunGit(t, cloneDir, "config", "glen.autoIsolate", "false")
	cfgOverride := gitcfg.Load(repo)
	if cfgOverride.AutoIsolate {
		t.Errorf("expected repo glen.autoIsolate=false to override global true")
	}
}

func TestEnsureInfoExclude_Idempotent(t *testing.T) {
	commonDir := filepath.Join(t.TempDir(), ".git")
	if err := gitcfg.EnsureInfoExclude(commonDir, "/.worktrees/"); err != nil {
		t.Fatalf("first EnsureInfoExclude: %v", err)
	}
	if err := gitcfg.EnsureInfoExclude(commonDir, "/.worktrees/"); err != nil {
		t.Fatalf("second EnsureInfoExclude: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(commonDir, "info", "exclude"))
	if err != nil {
		t.Fatalf("read exclude: %v", err)
	}
	if count := strings.Count(string(data), "/.worktrees/"); count != 1 {
		t.Errorf("exclude entry count = %d, want 1; content:\n%s", count, string(data))
	}
}

func requireReftableGit(t *testing.T) {
	t.Helper()
	probeDir := t.TempDir()
	cmd := exec.Command("git", "init", "--bare", "--ref-format=reftable", probeDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("local git does not support --ref-format=reftable: %v (%s)", err, strings.TrimSpace(string(out)))
	}
}

func TestReftable_HeadAndDefaultBranch(t *testing.T) {
	requireReftableGit(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	rootDir := t.TempDir()
	bareDir := filepath.Join(rootDir, ".bare")
	mainDir := filepath.Join(rootDir, "main")

	testutil.RunGit(t, rootDir, "init", "--bare", "--ref-format=reftable", "-b", "main", ".bare")
	if err := os.WriteFile(filepath.Join(rootDir, ".git"), []byte("gitdir: ./.bare\n"), 0o644); err != nil {
		t.Fatalf("write root .git pointer: %v", err)
	}
	testutil.RunGit(t, bareDir, "config", "extensions.worktreeConfig", "true")
	testutil.RunGit(t, bareDir, "config", "--unset-all", "core.bare")
	testutil.RunGit(t, bareDir, "config", "--worktree", "core.bare", "true")
	testutil.RunGit(t, bareDir, "worktree", "add", mainDir, "-b", "main")
	testutil.RunGit(t, mainDir, "config", "--worktree", "core.bare", "false")
	testutil.RunGit(t, mainDir, "config", "--worktree", "user.name", "Test User")
	testutil.RunGit(t, mainDir, "config", "--worktree", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("# Reftable Test\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	testutil.RunGit(t, mainDir, "add", "README.md")
	testutil.RunGit(t, mainDir, "commit", "-m", "Initial commit")

	wtDir := testutil.CreateFeatureWorktreeInWorkspace(t, bareDir, "feat-x", "feat/x")

	// Confirm the fixture actually writes Git's reftable stub HEAD sentinel.
	rawBareHead, err := os.ReadFile(filepath.Join(bareDir, "HEAD"))
	if err != nil {
		t.Fatalf("read .bare/HEAD: %v", err)
	}
	if strings.TrimSpace(string(rawBareHead)) != "ref: refs/heads/.invalid" {
		t.Fatalf("expected reftable stub HEAD, got %q", strings.TrimSpace(string(rawBareHead)))
	}

	rootRepo, ok := gitcfg.Discover(rootDir)
	if !ok {
		t.Fatalf("Discover(rootDir) = false")
	}
	mainRepo, ok := gitcfg.Discover(filepath.Join(mainDir, "README.md"))
	if !ok {
		t.Fatalf("Discover(mainDir) = false")
	}
	wtRepo, ok := gitcfg.Discover(filepath.Join(wtDir, "new.go"))
	if !ok {
		t.Fatalf("Discover(wtDir) = false")
	}

	if b, ok := gitcfg.ReadHeadBranch(mainRepo.GitDir); !ok || b != "main" {
		t.Errorf("ReadHeadBranch(main) = (%q, %v), want ('main', true)", b, ok)
	}
	if b, ok := gitcfg.ReadHeadBranch(wtRepo.GitDir); !ok || b != "feat/x" {
		t.Errorf("ReadHeadBranch(feat/x) = (%q, %v), want ('feat/x', true)", b, ok)
	}

	for name, r := range map[string]gitcfg.Repo{
		"root": rootRepo,
		"main": mainRepo,
		"wt":   wtRepo,
	} {
		cfg := gitcfg.Load(r)
		if cfg.DefaultBranch != "main" {
			t.Errorf("%s: DefaultBranch = %q, want 'main'", name, cfg.DefaultBranch)
		}
	}

	// Detached HEAD in a reftable worktree must return ("", false).
	testutil.RunGit(t, wtDir, "checkout", "--detach", "HEAD")
	if b, ok := gitcfg.ReadHeadBranch(wtRepo.GitDir); ok || b != "" {
		t.Errorf("ReadHeadBranch(detached) = (%q, %v), want ('', false)", b, ok)
	}

	// origin/HEAD symbolic ref in reftable must be respected for default branch detection.
	testutil.RunGit(t, bareDir, "branch", "trunk", "main")
	testutil.RunGit(t, bareDir, "update-ref", "refs/remotes/origin/trunk", "refs/heads/trunk")
	testutil.RunGit(t, bareDir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if cfg := gitcfg.Load(rootRepo); cfg.DefaultBranch != "trunk" {
		t.Errorf("DefaultBranch with reftable origin/HEAD=trunk = %q, want 'trunk'", cfg.DefaultBranch)
	}
}

func TestReftable_InvalidHeadSentinelFailsSafe(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	// Simulate unavailable git binary to ensure safe fallback without returning ".invalid".
	t.Setenv("PATH", "")

	root := t.TempDir()
	bareDir := filepath.Join(root, ".bare")
	wtGitDir := filepath.Join(bareDir, "worktrees", "x")
	wtDir := filepath.Join(root, "feat", "x")
	for _, d := range []string{bareDir, wtGitDir, wtDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	if err := os.WriteFile(filepath.Join(bareDir, "HEAD"), []byte("ref: refs/heads/.invalid\n"), 0o644); err != nil {
		t.Fatalf("write .bare/HEAD: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bareDir, "config"), []byte("[extensions]\n\trefstorage = reftable\n"), 0o644); err != nil {
		t.Fatalf("write .bare/config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "HEAD"), []byte("ref: refs/heads/.invalid\n"), 0o644); err != nil {
		t.Fatalf("write worktree HEAD: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
		t.Fatalf("write worktree .git: %v", err)
	}

	if b, ok := gitcfg.ReadHeadBranch(bareDir); ok || b != "" {
		t.Errorf("ReadHeadBranch(bareDir) = (%q, %v), want ('', false)", b, ok)
	}
	if b, ok := gitcfg.ReadHeadBranch(wtGitDir); ok || b != "" {
		t.Errorf("ReadHeadBranch(wtGitDir) = (%q, %v), want ('', false)", b, ok)
	}

	repo, ok := gitcfg.Discover(wtDir)
	if !ok {
		t.Fatalf("Discover(wtDir) = false")
	}
	cfg := gitcfg.Load(repo)
	if cfg.DefaultBranch != "main" {
		t.Errorf("DefaultBranch = %q, want 'main' fallback (never '.invalid')", cfg.DefaultBranch)
	}
}
