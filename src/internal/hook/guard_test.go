package hook

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"git-glen/internal/testutil"
)

// setupWorkspace builds a minimal on-disk bare layout. The guard only
// inspects the filesystem, so no git subprocess is needed.
func setupWorkspace(t *testing.T, head string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	for _, d := range []string{".bare", "main", "trunk", "feat/x"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	if head != "" {
		if err := os.WriteFile(filepath.Join(root, ".bare", "HEAD"), []byte(head), 0o644); err != nil {
			t.Fatalf("write HEAD: %v", err)
		}
	}
	return root
}

// setupSubdirWorkspace builds a minimal on-disk subdir layout (.git/ + .worktrees/feat/x).
func setupSubdirWorkspace(t *testing.T, head, extraConfig string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	wtGitDir := filepath.Join(gitDir, "worktrees", "x")
	wtCheckout := filepath.Join(repo, ".worktrees", "feat", "x")

	for _, d := range []string{filepath.Join(repo, "src"), wtGitDir, wtCheckout} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	cfg := "[glen]\n\tlayout = subdir\n" + extraConfig
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(cfg), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if head != "" {
		if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(head), 0o644); err != nil {
			t.Fatalf("write HEAD: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "HEAD"), []byte("ref: refs/heads/feat/x\n"), 0o644); err != nil {
		t.Fatalf("write worktree HEAD: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtCheckout, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
		t.Fatalf("write worktree .git pointer: %v", err)
	}
	return repo
}

func TestEvaluateDefaultBranchEdits(t *testing.T) {
	root := setupWorkspace(t, "ref: refs/heads/main\n")
	plain := t.TempDir()

	tests := []struct {
		name     string
		action   Action
		wantDeny bool
	}{
		{"AbsoluteInMain", Action{Paths: []string{filepath.Join(root, "main", "src", "a.go")}}, true},
		{"MainDirItself", Action{Paths: []string{filepath.Join(root, "main")}}, true},
		{"RelativeFromMain", Action{Cwd: filepath.Join(root, "main"), Paths: []string{"README.md"}}, true},
		{"RelativeEscapesToMain", Action{Cwd: filepath.Join(root, "feat", "x"), Paths: []string{"../../main/a.go"}}, true},
		{"FeatureWorktree", Action{Paths: []string{filepath.Join(root, "feat", "x", "a.go")}}, false},
		{"SiblingWithMainPrefix", Action{Paths: []string{filepath.Join(root, "mainline", "a.go")}}, false},
		{"WorkspaceRootFile", Action{Paths: []string{filepath.Join(root, "CLAUDE.md")}}, false},
		{"OutsideWorkspace", Action{Paths: []string{filepath.Join(plain, "a.go")}}, false},
		{"RelativeWithoutCwd", Action{Paths: []string{"main/a.go"}}, false},
		{"NoPaths", Action{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(tt.action)
			if got.Deny != tt.wantDeny {
				t.Errorf("Evaluate(%+v).Deny = %v, want %v (reason: %q)", tt.action, got.Deny, tt.wantDeny, got.Reason)
			}
			if got.Deny && got.Reason == "" {
				t.Errorf("denial must carry a reason")
			}
		})
	}
}

func TestEvaluateDefaultBranchEditsViaSymlink(t *testing.T) {
	root := setupWorkspace(t, "ref: refs/heads/main\n")

	if err := os.MkdirAll(filepath.Join(root, "main", ".agents", "rules"), 0o755); err != nil {
		t.Fatalf("mkdir main/.agents/rules: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "main", ".agents", "rules", "sdd.md"), []byte("# sdd\n"), 0o644); err != nil {
		t.Fatalf("write sdd.md: %v", err)
	}
	if err := os.Symlink(filepath.Join("main", ".agents"), filepath.Join(root, ".agents")); err != nil {
		t.Fatalf("symlink .agents: %v", err)
	}
	if err := os.Symlink(filepath.Join("main", "AGENTS.md"), filepath.Join(root, "AGENTS.md")); err != nil {
		t.Fatalf("symlink broken AGENTS.md: %v", err)
	}
	if err := os.Symlink(filepath.Join("feat", "x"), filepath.Join(root, "feat-link")); err != nil {
		t.Fatalf("symlink feat-link: %v", err)
	}

	tests := []struct {
		name     string
		path     string
		wantDeny bool
	}{
		{"ExistingFileViaRootAgentsSymlink", filepath.Join(root, ".agents", "rules", "sdd.md"), true},
		{"NewFileViaRootAgentsSymlink", filepath.Join(root, ".agents", "rules", "new.md"), true},
		{"BrokenSymlinkTargetingMain", filepath.Join(root, "AGENTS.md"), true},
		{"SymlinkTargetingFeatureWorktree", filepath.Join(root, "feat-link", "a.go"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(Action{Paths: []string{tt.path}})
			if got.Deny != tt.wantDeny {
				t.Errorf("Evaluate(%s).Deny = %v, want %v (reason: %q)", tt.path, got.Deny, tt.wantDeny, got.Reason)
			}
		})
	}
}

func TestEvaluateFollowsBareHEAD(t *testing.T) {
	root := setupWorkspace(t, "ref: refs/heads/trunk\n")

	if d := Evaluate(Action{Paths: []string{filepath.Join(root, "trunk", "a.go")}}); !d.Deny {
		t.Errorf("expected edit in trunk/ to be denied when HEAD is trunk")
	}
	if d := Evaluate(Action{Paths: []string{filepath.Join(root, "main", "a.go")}}); d.Deny {
		t.Errorf("expected edit in main/ to be allowed when HEAD is trunk, got %q", d.Reason)
	}
}

func TestEvaluateMissingHEADDefaultsToMain(t *testing.T) {
	root := setupWorkspace(t, "")
	if d := Evaluate(Action{Paths: []string{filepath.Join(root, "main", "a.go")}}); !d.Deny {
		t.Errorf("expected edit in main/ to be denied when HEAD is unreadable")
	}
}

func TestEvaluateOverrideEnv(t *testing.T) {
	root := setupWorkspace(t, "ref: refs/heads/main\n")
	t.Setenv(EnvAllowDefaultBranchEdits, "1")
	if d := Evaluate(Action{Paths: []string{filepath.Join(root, "main", "a.go")}}); d.Deny {
		t.Errorf("expected %s to allow edits in main/, got %q", EnvAllowDefaultBranchEdits, d.Reason)
	}
}

func TestEvaluateSubdirLayout_GuardsMainAndAllowsWorktrees(t *testing.T) {
	repo := setupSubdirWorkspace(t, "ref: refs/heads/main\n", "")
	wtDir := filepath.Join(repo, ".worktrees", "feat", "x")

	if err := os.Symlink(filepath.Join(repo, "src"), filepath.Join(wtDir, "escape")); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}

	tests := []struct {
		name     string
		action   Action
		wantDeny bool
	}{
		{"RootCheckoutFile", Action{Paths: []string{filepath.Join(repo, "src", "app.go")}}, true},
		{"RelativeFromRootCheckout", Action{Cwd: repo, Paths: []string{"README.md"}}, true},
		{"LinkedSubdirWorktreeExistingDir", Action{Paths: []string{filepath.Join(wtDir, "a.go")}}, false},
		{"LinkedSubdirWorktreeNewNestedDir", Action{Paths: []string{filepath.Join(wtDir, "pkg", "new", "b.go")}}, false},
		{"SymlinkEscapeFromWorktreeToRoot", Action{Paths: []string{filepath.Join(wtDir, "escape", "app.go")}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(tt.action)
			if got.Deny != tt.wantDeny {
				t.Errorf("Evaluate(%+v).Deny = %v, want %v (reason: %q)", tt.action, got.Deny, tt.wantDeny, got.Reason)
			}
		})
	}
}

func TestEvaluateSubdirLayout_AllowsNonDefaultBranchAndProtectMainFalse(t *testing.T) {
	t.Run("RootCheckedOutOnFeatureBranch", func(t *testing.T) {
		repo := setupSubdirWorkspace(t, "ref: refs/heads/feat/local\n", "\tdefaultBranch = main\n")
		if d := Evaluate(Action{Paths: []string{filepath.Join(repo, "src", "app.go")}}); d.Deny {
			t.Errorf("expected edit on non-default branch in subdir root to be allowed, got %q", d.Reason)
		}
	})

	t.Run("ProtectMainDisabledInConfig", func(t *testing.T) {
		repo := setupSubdirWorkspace(t, "ref: refs/heads/main\n", "\tprotectMain = false\n")
		if d := Evaluate(Action{Paths: []string{filepath.Join(repo, "src", "app.go")}}); d.Deny {
			t.Errorf("expected protectMain=false to allow main edits, got %q", d.Reason)
		}
	})

	t.Run("UninitializedStandardClonePassesThrough", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		clone := t.TempDir()
		if err := os.MkdirAll(filepath.Join(clone, ".git"), 0o755); err != nil {
			t.Fatalf("mkdir .git: %v", err)
		}
		if err := os.WriteFile(filepath.Join(clone, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
			t.Fatalf("write HEAD: %v", err)
		}
		if err := os.WriteFile(filepath.Join(clone, ".git", "config"), []byte("[core]\n\tbare = false\n"), 0o644); err != nil {
			t.Fatalf("write config: %v", err)
		}
		if d := Evaluate(Action{Paths: []string{filepath.Join(clone, "README.md")}}); d.Deny {
			t.Errorf("expected uninitialized clone to allow edits on main, got %q", d.Reason)
		}
		if _, ok := FindWorkspace(clone); ok {
			t.Errorf("expected FindWorkspace=false on uninitialized clone")
		}
	})
}

// addBareWorktree wires a synthetic linked worktree under a bare workspace root
// with .git -> .bare/worktrees/<id>, commondir, and HEAD.
func addBareWorktree(t *testing.T, root, id, relPath, head string) string {
	t.Helper()
	wtGitDir := filepath.Join(root, ".bare", "worktrees", id)
	wtDir := filepath.Join(root, filepath.FromSlash(relPath))
	for _, d := range []string{wtGitDir, wtDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "HEAD"), []byte(head), 0o644); err != nil {
		t.Fatalf("write worktree HEAD: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
		t.Fatalf("write worktree .git: %v", err)
	}
	return wtDir
}

func TestEvaluateSpawnAutoIsolate_InitializedAndReadOnlyAllowlist(t *testing.T) {
	bareRoot := setupWorkspace(t, "ref: refs/heads/main\n")
	bareMain := addBareWorktree(t, bareRoot, "main", "main", "ref: refs/heads/main\n")
	bareFeat := addBareWorktree(t, bareRoot, "x", "feat/x", "ref: refs/heads/feat/x\n")
	subdirRepo := setupSubdirWorkspace(t, "ref: refs/heads/main\n", "\treadOnlyAgents = custom-ro, helper-*\n")

	for _, tc := range []struct {
		name string
		cwd  string
	}{
		{"BareLinkedMainWorktree", bareMain},
		{"BareLinkedFeatureWorktree", bareFeat},
		{"SubdirWorkspace", subdirRepo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Omitted and "inherit" workspace values are upgraded to "share"
			for _, ws := range []string{"", "inherit"} {
				d := Evaluate(Action{
					Cwd: tc.cwd,
					Spawn: &SpawnAction{
						AgentIdent:   "self",
						Workspace:    ws,
						WorkspaceKey: "Workspace",
					},
				})
				if d.Deny || d.Overwrite["Workspace"] != "share" {
					t.Errorf("ws=%q: got %+v, want Overwrite[Workspace]=share", ws, d)
				}
			}

			// Explicit "share" and "branch" pass through untouched
			for _, ws := range []string{"share", "branch"} {
				d := Evaluate(Action{
					Cwd: tc.cwd,
					Spawn: &SpawnAction{
						AgentIdent:   "coder",
						Workspace:    ws,
						WorkspaceKey: "workspace",
					},
				})
				if len(d.Overwrite) != 0 {
					t.Errorf("ws=%q: got unexpected overwrite %+v", ws, d.Overwrite)
				}
			}

			// Read-only built-in patterns pass through untouched
			for _, ro := range []string{
				"explore", "plan", "narrator", "monitor",
				"research-web", "code-researcher", "pr-reviewer",
				"sdd-auditor", "doc_reviewer", "verifier-1", "app-guide",
			} {
				d := Evaluate(Action{
					Cwd: tc.cwd,
					Spawn: &SpawnAction{
						AgentIdent:   ro,
						Workspace:    "inherit",
						WorkspaceKey: "workspace",
					},
				})
				if len(d.Overwrite) != 0 {
					t.Errorf("read-only agent %q should not be rewritten, got %+v", ro, d.Overwrite)
				}
			}
		})
	}

	// Custom glen.readOnlyAgents patterns configured in subdirRepo
	for _, custom := range []string{"custom-ro", "helper-docs"} {
		d := Evaluate(Action{
			Cwd: subdirRepo,
			Spawn: &SpawnAction{
				AgentIdent:   custom,
				Workspace:    "",
				WorkspaceKey: "Workspace",
			},
		})
		if len(d.Overwrite) != 0 {
			t.Errorf("custom readOnlyAgents %q should pass through, got %+v", custom, d.Overwrite)
		}
	}
}

func TestEvaluateSpawnAutoIsolate_SkipsPureBareRoot(t *testing.T) {
	bareRoot := setupWorkspace(t, "ref: refs/heads/main\n")
	if err := os.WriteFile(filepath.Join(bareRoot, ".git"), []byte("gitdir: ./.bare\n"), 0o644); err != nil {
		t.Fatalf("write root .git pointer: %v", err)
	}
	bareMain := addBareWorktree(t, bareRoot, "main", "main", "ref: refs/heads/main\n")
	bareFeat := addBareWorktree(t, bareRoot, "x", "feat/x", "ref: refs/heads/feat/x\n")
	subdirRepo := setupSubdirWorkspace(t, "ref: refs/heads/main\n", "")

	// Even with explicit env override, pure bare roots have no working tree and
	// must pass through untouched so Antigravity's worktree backend never runs
	// git diff against a bare root.
	t.Setenv(EnvAutoIsolate, "1")

	for _, sp := range []*SpawnAction{
		{AgentIdent: "self", Workspace: "", WorkspaceKey: "Workspace"},
		{AgentIdent: "coder", Workspace: "inherit", WorkspaceKey: "workspace"},
	} {
		if d := Evaluate(Action{Cwd: bareRoot, Spawn: sp}); d.Deny || len(d.Overwrite) != 0 {
			t.Errorf("bare root with %+v: got %+v, want empty pass-through Decision", sp, d)
		}
	}

	// Real working trees (linked worktrees and subdir clones) still auto-isolate.
	for name, cwd := range map[string]string{
		"BareMain":   bareMain,
		"BareFeat":   bareFeat,
		"SubdirRepo": subdirRepo,
	} {
		d := Evaluate(Action{
			Cwd:   cwd,
			Spawn: &SpawnAction{AgentIdent: "coder", Workspace: "inherit", WorkspaceKey: "workspace"},
		})
		if d.Deny || d.Overwrite["workspace"] != "share" {
			t.Errorf("%s: got %+v, want Overwrite[workspace]=share", name, d)
		}
	}
}

func TestEvaluate_ReftableBareWorkspace(t *testing.T) {
	t.Run("RealReftableRepository", func(t *testing.T) {
		probeDir := t.TempDir()
		if out, err := exec.Command("git", "init", "--bare", "--ref-format=reftable", probeDir).CombinedOutput(); err != nil {
			t.Skipf("local git does not support --ref-format=reftable: %v (%s)", err, strings.TrimSpace(string(out)))
		}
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
		if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("# Reftable Guard Test\n"), 0o644); err != nil {
			t.Fatalf("write README.md: %v", err)
		}
		testutil.RunGit(t, mainDir, "add", "README.md")
		testutil.RunGit(t, mainDir, "commit", "-m", "Initial commit")

		wtDir := testutil.CreateFeatureWorktreeInWorkspace(t, bareDir, "feat-x", "feat/x")

		// No explicit glen.defaultBranch is configured: main/ must be denied and feat/x/ allowed.
		if d := Evaluate(Action{Paths: []string{filepath.Join(mainDir, "app.go")}}); !d.Deny {
			t.Errorf("expected edit in reftable main/ to be denied, got %+v", d)
		}
		if d := Evaluate(Action{Paths: []string{filepath.Join(wtDir, "app.go")}}); d.Deny {
			t.Errorf("expected edit in reftable feat/x/ to be allowed, got %q", d.Reason)
		}
	})

	t.Run("SyntheticInvalidSentinel", func(t *testing.T) {
		root := setupWorkspace(t, "ref: refs/heads/.invalid\n")
		addBareWorktree(t, root, "main", "main", "ref: refs/heads/.invalid\n")
		addBareWorktree(t, root, "x", "feat/x", "ref: refs/heads/.invalid\n")

		if d := Evaluate(Action{Paths: []string{filepath.Join(root, "main", "a.go")}}); !d.Deny {
			t.Errorf("expected edit in main/ to be denied under .invalid sentinel")
		}
		if d := Evaluate(Action{Paths: []string{filepath.Join(root, "feat", "x", "a.go")}}); d.Deny {
			t.Errorf("expected edit in feat/x/ to be allowed under .invalid sentinel, got %q", d.Reason)
		}
	})
}

func TestEvaluateSpawnAutoIsolate_PrecedenceAndUninitializedRepos(t *testing.T) {
	uninit := t.TempDir()
	if err := os.MkdirAll(filepath.Join(uninit, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(uninit, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatalf("write HEAD: %v", err)
	}
	if err := os.WriteFile(filepath.Join(uninit, ".git", "config"), []byte("[core]\n\tbare = false\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	spawn := &SpawnAction{AgentIdent: "coder", Workspace: "inherit", WorkspaceKey: "workspace"}

	t.Run("OffByDefaultInUninitializedClone", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		if d := Evaluate(Action{Cwd: uninit, Spawn: spawn}); len(d.Overwrite) != 0 {
			t.Errorf("expected no overwrite in uninitialized clone by default, got %+v", d.Overwrite)
		}
	})

	t.Run("EnabledInUninitializedCloneViaGlobalConfig", func(t *testing.T) {
		globalCfg := filepath.Join(t.TempDir(), "gitconfig")
		if err := os.WriteFile(globalCfg, []byte("[glen]\n\tautoIsolate = true\n"), 0o644); err != nil {
			t.Fatalf("write global config: %v", err)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)

		d := Evaluate(Action{Cwd: uninit, Spawn: spawn})
		if d.Overwrite["workspace"] != "share" {
			t.Errorf("expected global autoIsolate=true to isolate uninitialized clone, got %+v", d)
		}
	})

	t.Run("RepoFalseOverridesGlobalTrue", func(t *testing.T) {
		globalCfg := filepath.Join(t.TempDir(), "gitconfig")
		if err := os.WriteFile(globalCfg, []byte("[glen]\n\tautoIsolate = true\n"), 0o644); err != nil {
			t.Fatalf("write global config: %v", err)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)

		repo := setupSubdirWorkspace(t, "ref: refs/heads/main\n", "\tautoIsolate = false\n")
		t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
		if d := Evaluate(Action{Cwd: repo, Spawn: spawn}); len(d.Overwrite) != 0 {
			t.Errorf("expected repo autoIsolate=false to disable rewrite, got %+v", d.Overwrite)
		}
	})

	t.Run("EnvOverrideAndNonGitDir", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv(EnvAutoIsolate, "1")
		if d := Evaluate(Action{Cwd: uninit, Spawn: spawn}); d.Overwrite["workspace"] != "share" {
			t.Errorf("expected %s=1 to enable rewrite in uninitialized git repo, got %+v", EnvAutoIsolate, d)
		}
		nonGit := t.TempDir()
		if d := Evaluate(Action{Cwd: nonGit, Spawn: spawn}); len(d.Overwrite) != 0 {
			t.Errorf("expected non-git directory never to rewrite workspace, got %+v", d.Overwrite)
		}
	})
}

func TestEvaluateDeleteBranchMerge(t *testing.T) {
	tests := []struct {
		command  string
		wantDeny bool
	}{
		{"gh pr merge 12 --squash --delete-branch", true},
		{"gh pr merge --squash -d", true},
		{"gh pr merge 12 --delete-branch=true", true},
		{"cd main && gh pr merge 12 -d", true},
		{"gh pr merge 12 --squash", false},
		{"gh pr view 12 && git branch -d feat/x", false},
		{"git branch -d feat/x", false},
		{"echo gh pr merge", false},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			got := Evaluate(Action{Command: tt.command})
			if got.Deny != tt.wantDeny {
				t.Errorf("Evaluate(%q).Deny = %v, want %v", tt.command, got.Deny, tt.wantDeny)
			}
		})
	}
}
