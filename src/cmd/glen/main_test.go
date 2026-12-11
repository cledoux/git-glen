package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git-glen/internal/testutil"
	"git-glen/worktree"
)

func TestRunGlenCommand_Init(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("Greenfield", func(t *testing.T) {
		emptyDir := testutil.SetupGreenfieldDirectory(t)
		var stdout, stderr bytes.Buffer

		code := RunGlenCommand(ctx, []string{"init", emptyDir}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit code 0, got %d (stderr: %s)", code, stderr.String())
		}

		out := stdout.String()
		if !strings.Contains(out, "=== Glen Workspace Initialized (subdir) ===") {
			t.Errorf("expected subdir header in stdout, got: %s", out)
		}
		if !strings.Contains(out, "greenfield") {
			t.Errorf("expected greenfield scenario in stdout, got: %s", out)
		}
		if info, err := os.Stat(filepath.Join(emptyDir, ".git")); err != nil || !info.IsDir() {
			t.Errorf("expected .git/ directory to exist: %v", err)
		}
		if _, err := os.Stat(filepath.Join(emptyDir, ".bare")); !os.IsNotExist(err) {
			t.Errorf("expected no .bare/ by default, got err=%v", err)
		}
	})

	t.Run("GreenfieldBare", func(t *testing.T) {
		emptyDir := testutil.SetupGreenfieldDirectory(t)
		var stdout, stderr bytes.Buffer

		code := RunGlenCommand(ctx, []string{"init", "--layout=bare", emptyDir}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit code 0, got %d (stderr: %s)", code, stderr.String())
		}

		out := stdout.String()
		if !strings.Contains(out, "=== Glen Workspace Initialized (bare) ===") {
			t.Errorf("expected bare header in stdout, got: %s", out)
		}
		if _, err := os.Stat(filepath.Join(emptyDir, ".git")); err != nil {
			t.Errorf("expected root .git pointer to exist: %v", err)
		}
	})

	t.Run("AgentLinks", func(t *testing.T) {
		cloneDir := testutil.SetupStandardClone(t, false)
		if err := os.MkdirAll(filepath.Join(cloneDir, ".agents", "rules"), 0o755); err != nil {
			t.Fatalf("mkdir .agents/rules: %v", err)
		}
		if err := os.WriteFile(filepath.Join(cloneDir, ".agents", "rules", "sdd.md"), []byte("# SDD\n"), 0o644); err != nil {
			t.Fatalf("write sdd.md: %v", err)
		}
		testutil.RunGit(t, cloneDir, "add", ".agents")
		testutil.RunGit(t, cloneDir, "commit", "-m", "Add .agents rules")

		var stdout, stderr bytes.Buffer
		code := RunGlenCommand(ctx, []string{"init", "--layout=bare", cloneDir}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("glen init failed with code %d: %s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "Agent Links:    .agents") {
			t.Errorf("expected Agent Links line in stdout, got:\n%s", stdout.String())
		}
		got, err := os.Readlink(filepath.Join(cloneDir, ".agents"))
		if err != nil || got != filepath.Join("main", ".agents") {
			t.Errorf("root .agents -> %q, want %q (err=%v)", got, filepath.Join("main", ".agents"), err)
		}
	})

	t.Run("RejectsInvalidLayoutFlag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunGlenCommand(ctx, []string{"init", "--layout=invalid", t.TempDir()}, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "unsupported layout") {
			t.Errorf("got code=%d stderr=%q, want code 2 and unsupported layout message", code, stderr.String())
		}
	})
}

func TestRunGlenCommand_UninitializedCloneBehavior(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cloneDir := testutil.SetupStandardClone(t, false)

	// 1. glen list reports uninitialized layout status clearly
	var stdout, stderr bytes.Buffer
	code := RunGlenCommand(ctx, []string{"list", "-C", cloneDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen list on uninitialized clone failed (%d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "uninitialized") {
		t.Errorf("expected 'uninitialized' in glen list output, got:\n%s", stdout.String())
	}

	// 2. glen create fails fast with actionable remediation
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"create", "feat/x", "-C", cloneDir, "--fetch=false"}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected glen create on uninitialized clone to fail fast")
	}
	if !strings.Contains(stderr.String(), "--layout=bare") {
		t.Errorf("expected remediation mentioning --layout=bare in stderr, got:\n%s", stderr.String())
	}
}

func TestRunGlenCommand_SubdirLifecycle(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Dirty clone initializes cleanly with --layout=subdir
	cloneDir := testutil.SetupStandardClone(t, true)

	var stdout, stderr bytes.Buffer
	code := RunGlenCommand(ctx, []string{"init", "--layout=subdir", cloneDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen init --layout=subdir failed (%d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "=== Glen Workspace Initialized (subdir) ===") {
		t.Errorf("unexpected init stdout:\n%s", stdout.String())
	}

	// Create nested feature worktree inside .worktrees/feat/subdir-test
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{
		"create", "feat/subdir-test",
		"-C", cloneDir,
		"--fetch=false",
		"--name", "Beckett",
		"--email", "user+beckett@example.com",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen create in subdir failed (%d): %s", code, stderr.String())
	}

	expectedWT := filepath.Join(cloneDir, ".worktrees", "feat", "subdir-test")
	if _, err := os.Stat(expectedWT); err != nil {
		t.Fatalf("expected subdir worktree %s to exist: %v", expectedWT, err)
	}

	// Remove from inside the linked worktree itself
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"remove", "feat/subdir-test", "-C", expectedWT}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen remove in subdir failed (%d): %s", code, stderr.String())
	}
	if _, err := os.Stat(expectedWT); !os.IsNotExist(err) {
		t.Errorf("expected %s to be removed", expectedWT)
	}
}

func TestRunGlenCommand_Lifecycle(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rootDir, bareDir, _ := testutil.SetupPureBareWorkspace(t)

	// 1. Create a feature worktree with author identity
	var stdout, stderr bytes.Buffer
	code := RunGlenCommand(ctx, []string{
		"create", "feat/glen-test",
		"-C", rootDir,
		"--fetch=false",
		"--name", "Archer",
		"--email", "user+archer@example.com",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen create failed with code %d: %s", code, stderr.String())
	}

	expectedWT := filepath.Join(rootDir, "feat", "glen-test")
	if !strings.Contains(stdout.String(), expectedWT) {
		t.Errorf("expected stdout to contain %s, got: %s", expectedWT, stdout.String())
	}
	if _, err := os.Stat(expectedWT); err != nil {
		t.Fatalf("expected worktree directory %s to exist: %v", expectedWT, err)
	}

	gotName := testutil.RunGit(t, expectedWT, "config", "--get", "user.name")
	if gotName != "Archer" {
		t.Errorf("user.name = %q, want %q", gotName, "Archer")
	}

	// 2. List worktrees (JSON)
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"list", "-C", rootDir, "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen list --json failed with code %d: %s", code, stderr.String())
	}
	var wts []worktree.WorktreeInfo
	if err := json.Unmarshal(stdout.Bytes(), &wts); err != nil {
		t.Fatalf("failed to unmarshal worktree list JSON: %v (raw: %s)", err, stdout.String())
	}
	if len(wts) != 3 {
		t.Errorf("expected 3 worktrees (.bare, main, feat/glen-test), got %d: %+v", len(wts), wts)
	}

	// 3. Remove worktree
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"remove", "feat/glen-test", "-C", rootDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen remove failed with code %d: %s", code, stderr.String())
	}
	if _, err := os.Stat(expectedWT); !os.IsNotExist(err) {
		t.Errorf("expected worktree directory %s to be removed", expectedWT)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "feat")); !os.IsNotExist(err) {
		t.Errorf("expected empty parent branch directory %s to be removed", filepath.Join(rootDir, "feat"))
	}

	branches := testutil.RunGit(t, bareDir, "branch", "--list", "feat/glen-test")
	if strings.TrimSpace(branches) != "" {
		t.Errorf("expected branch feat/glen-test to be deleted, got: %s", branches)
	}

	// 4. Prune worktrees
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"prune", "-C", rootDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen prune failed with code %d: %s", code, stderr.String())
	}
}

func TestRunGlenCommand_VSCodeWorkspaceSync(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	emptyDir := testutil.SetupGreenfieldDirectory(t)
	wsPath := filepath.Join(emptyDir, filepath.Base(emptyDir)+".code-workspace")

	// 1. Bare init without --vscode does NOT create .code-workspace
	var stdout, stderr bytes.Buffer
	code := RunGlenCommand(ctx, []string{"init", "--layout=bare", emptyDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen init failed with code %d: %s", code, stderr.String())
	}
	if _, err := os.Stat(wsPath); !os.IsNotExist(err) {
		t.Fatalf("expected no .code-workspace without --vscode, got err=%v", err)
	}

	// 2. Running glen init --vscode on the existing bare repo (bare-repair) creates .code-workspace
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"init", "--vscode", emptyDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen init --vscode failed with code %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "VSCode File:") {
		t.Errorf("expected stdout to include VSCode File:, got:\n%s", stdout.String())
	}
	if _, err := os.Stat(wsPath); err != nil {
		t.Fatalf("expected .code-workspace to exist at %s: %v", wsPath, err)
	}

	checkFolders := func(wantNames ...string) {
		t.Helper()
		data, err := os.ReadFile(wsPath)
		if err != nil {
			t.Fatalf("failed to read %s: %v", wsPath, err)
		}
		var parsed struct {
			Folders []worktree.VSCodeFolder `json:"folders"`
		}
		if err := json.Unmarshal(data, &parsed); err != nil {
			t.Fatalf("failed to unmarshal %s: %v", wsPath, err)
		}
		if len(parsed.Folders) != len(wantNames) {
			t.Fatalf("folders count = %d (%+v), want %d (%v)", len(parsed.Folders), parsed.Folders, len(wantNames), wantNames)
		}
		for i, name := range wantNames {
			if parsed.Folders[i].Name != name || parsed.Folders[i].Path != name {
				t.Errorf("folder[%d] = %+v, want name/path %q", i, parsed.Folders[i], name)
			}
		}
	}

	checkFolders("main")

	// 3. glen create adds new worktree to .code-workspace
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"create", "feat/101-auth", "-C", emptyDir, "--fetch=false"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen create feat/101-auth failed: %s", stderr.String())
	}
	checkFolders("main", "feat/101-auth")

	// 4. glen create a second worktree, then delete its directory and run glen prune
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"create", "feat/102-prune-me", "-C", emptyDir, "--fetch=false"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen create feat/102-prune-me failed: %s", stderr.String())
	}
	checkFolders("main", "feat/101-auth", "feat/102-prune-me")

	if err := os.RemoveAll(filepath.Join(emptyDir, "feat", "102-prune-me")); err != nil {
		t.Fatalf("failed to remove feat/102-prune-me dir: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"prune", "-C", emptyDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen prune failed: %s", stderr.String())
	}
	checkFolders("main", "feat/101-auth")

	// 5. glen remove removes feat/101-auth from .code-workspace
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"remove", "feat/101-auth", "-C", emptyDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen remove feat/101-auth failed: %s", stderr.String())
	}
	checkFolders("main")
}

func TestRunGlenCommand_InitUnsafeHooksGuard(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_TEMPLATE_DIR", "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("InitBlocksByDefaultAndSucceedsWithAllowFlag", func(t *testing.T) {
		cloneDir := testutil.SetupStandardClone(t, false)
		hooksDir := filepath.Join(cloneDir, ".git", "hooks")
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatalf("mkdir hooks: %v", err)
		}
		rewriteHook := filepath.Join(hooksDir, "post-rewrite")
		if err := os.WriteFile(rewriteHook, []byte("#!/bin/sh\ncase \"$1\" in\n  rebase) exec .git/hooks/post-merge ;;\nesac\n"), 0o755); err != nil {
			t.Fatalf("write post-rewrite: %v", err)
		}

		// 1. Default glen init blocks without modifying the repository.
		var stdout, stderr bytes.Buffer
		code := RunGlenCommand(ctx, []string{"init", cloneDir}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit code 1, got %d (stdout: %s, stderr: %s)", code, stdout.String(), stderr.String())
		}
		errOut := stderr.String()
		for _, want := range []string{
			"[ERROR] Refusing to initialize worktree workspace: found worktree-unsafe Git hooks.",
			rewriteHook + ":3:",
			"git rev-parse --git-path hooks",
			"git rev-parse --git-dir",
			"glen init --allow-unsafe-hooks " + cloneDir,
		} {
			if !strings.Contains(errOut, want) {
				t.Errorf("stderr missing %q:\n%s", want, errOut)
			}
		}
		if _, err := os.Stat(filepath.Join(cloneDir, ".worktrees")); !os.IsNotExist(err) {
			t.Errorf("expected .worktrees not to exist after blocked init, got err=%v", err)
		}

		// 2. Explicit --allow-unsafe-hooks proceeds and emits a non-blocking warning.
		stdout.Reset()
		stderr.Reset()
		code = RunGlenCommand(ctx, []string{"init", "--allow-unsafe-hooks", cloneDir}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit code 0 with --allow-unsafe-hooks, got %d (stderr: %s)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "[WARNING] Proceeding with --allow-unsafe-hooks") || !strings.Contains(stderr.String(), rewriteHook) {
			t.Errorf("expected warning listing %s on stderr, got:\n%s", rewriteHook, stderr.String())
		}
		if !strings.Contains(stdout.String(), "=== Glen Workspace Initialized (subdir) ===") {
			t.Errorf("expected init summary on stdout, got:\n%s", stdout.String())
		}
		if _, err := os.Stat(filepath.Join(cloneDir, ".worktrees")); err != nil {
			t.Errorf("expected .worktrees to exist after allowed init: %v", err)
		}
	})

	t.Run("RepairPreservesSubcommandInRemediationAndAllowsOverride", func(t *testing.T) {
		rootDir, bareDir, _ := testutil.SetupPureBareWorkspace(t)
		hooksDir := filepath.Join(bareDir, "hooks")
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatalf("mkdir bare hooks: %v", err)
		}
		commitHook := filepath.Join(hooksDir, "post-commit")
		if err := os.WriteFile(commitHook, []byte("#!/bin/sh\n.git/hooks/ctags >/dev/null 2>&1 &\n"), 0o755); err != nil {
			t.Fatalf("write post-commit: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := RunGlenCommand(ctx, []string{"repair", rootDir}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit code 1 on repair with unsafe hooks, got %d (stderr: %s)", code, stderr.String())
		}
		errOut := stderr.String()
		if !strings.Contains(errOut, "Refusing to repair worktree workspace") {
			t.Errorf("expected repair wording in stderr, got:\n%s", errOut)
		}
		if !strings.Contains(errOut, "glen repair --allow-unsafe-hooks "+rootDir) {
			t.Errorf("expected repair bypass command in stderr, got:\n%s", errOut)
		}

		stdout.Reset()
		stderr.Reset()
		code = RunGlenCommand(ctx, []string{"repair", "--allow-unsafe-hooks", rootDir}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit code 0 on repair --allow-unsafe-hooks, got %d (stderr: %s)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "[WARNING] Proceeding with --allow-unsafe-hooks") {
			t.Errorf("expected warning on stderr, got:\n%s", stderr.String())
		}
	})
}
