package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git-glen/internal/testutil"
)

func TestHasHardcodedDotGitPath(t *testing.T) {
	tests := []struct {
		name string
		line string
		want bool
	}{
		// True positives: hardcoded relative .git/ paths that fail in linked worktrees
		{name: "BareDotGitHookCall", line: `.git/hooks/ctags >/dev/null 2>&1 &`, want: true},
		{name: "ExecDotGitPostMerge", line: `  rebase) exec .git/hooks/post-merge ;;`, want: true},
		{name: "TrapDotGitTags", line: `trap "rm -f .git/tags.$$" EXIT`, want: true},
		{name: "ShortFlagGluedDotGit", line: `ctags --tag-relative -Rf.git/tags.$$ --exclude=.git --languages=-javascript,sql`, want: true},
		{name: "MvDotGitTags", line: `mv .git/tags.$$ .git/tags`, want: true},
		{name: "DotSlashDotGit", line: `./.git/hooks/post-merge`, want: true},
		{name: "PwdVarDotGit", line: `"$PWD/.git/hooks/ctags"`, want: true},
		{name: "BracedPwdVarDotGit", line: `"${PWD}/.git/tags"`, want: true},
		{name: "SubshellToplevelDotGit", line: `"$(git rev-parse --show-toplevel)/.git/hooks/ctags"`, want: true},
		{name: "AssignmentDotGit", line: `TAGFILE=.git/tags`, want: true},
		{name: "RedirectDotGit", line: `cat <.git/MERGE_MSG`, want: true},
		{name: "QuotedPythonOpen", line: `open(".git/HEAD")`, want: true},

		// True negatives: comments, worktree-safe lookups, exclude flags, URLs, bare repo paths
		{name: "FullLineShellComment", line: `# exec .git/hooks/post-merge`, want: false},
		{name: "IndentedPerlComment", line: `	# open (my $fh, ">", ".git/watchman-output.out");`, want: false},
		{name: "JSLineComment", line: `// .git/hooks/pre-commit`, want: false},
		{name: "InlineCommentAfterSafeCode", line: `hooks_dir=$(git rev-parse --git-path hooks) # replaces .git/hooks/`, want: false},
		{name: "GitRevParseGitDir", line: `git_dir=$(git rev-parse --git-dir)`, want: false},
		{name: "ExcludeEqualsNoSlash", line: `ctags --tag-relative -L "$tmp_files" -f "$tmp_tags" --exclude=.git`, want: false},
		{name: "ExcludeEqualsSlash", line: `ctags --exclude=.git/ -R`, want: false},
		{name: "ExcludeEqualsQuotedSlash", line: `ctags --exclude=".git/" -R`, want: false},
		{name: "ExcludeSpaceSeparated", line: `rsync --exclude .git/ src dst`, want: false},
		{name: "ExcludeDirDotSlash", line: `tar --exclude-dir=./.git/ -cf out.tar .`, want: false},
		{name: "FindGlobPattern", line: `find . -path '*/.git/*' -prune`, want: false},
		{name: "RegexEscapedDotGit", line: `grep -v '\.git/' file.txt`, want: false},
		{name: "HTTPSRepoDotGitURL", line: `curl https://example.com/my-repo.git/info/refs`, want: false},
		{name: "BareRepoPath", line: `git clone /srv/bare-repo.git/hooks`, want: false},
		{name: "AbsolutePathToDotGit", line: `exec /srv/main-checkout/.git/hooks/post-merge`, want: false},
		{name: "ShellParamPrefixStrip", line: `rel=${p#.git/}`, want: false},
		{name: "PlainDotGitWithoutSlash", line: `if [ -d .git ]; then echo ok; fi`, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code := stripScriptComment(tc.line)
			got := code != "" && hasHardcodedDotGitPath(code)
			if got != tc.want {
				t.Errorf("line %q (stripped %q): got %v, want %v", tc.line, code, got, tc.want)
			}
		})
	}
}

func writeHook(t *testing.T, dir, name, content string, perm os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), perm); err != nil {
		t.Fatalf("write hook %s: %v", p, err)
	}
	return p
}

func TestCheckHooksDir(t *testing.T) {
	hooksDir := filepath.Join(t.TempDir(), "hooks")

	// Unsafe executable hooks (matching classic ctags template)
	ctagsPath := writeHook(t, hooksDir, "ctags", "#!/bin/sh\nset -e\ntrap \"rm -f .git/tags.$$\" EXIT\nctags --tag-relative -Rf.git/tags.$$ --exclude=.git\nmv .git/tags.$$ .git/tags\n", 0o755)
	rewritePath := writeHook(t, hooksDir, "post-rewrite", "#!/bin/sh\ncase \"$1\" in\n  rebase) exec .git/hooks/post-merge ;;\nesac\n", 0o755)

	// Safe executable hook (worktree-aware)
	writeHook(t, hooksDir, "post-commit", "#!/bin/sh\nhooks_dir=$(git rev-parse --git-path hooks 2>/dev/null) || exit 0\n[ -x \"$hooks_dir/ctags\" ] && \"$hooks_dir/ctags\" </dev/null >/dev/null 2>&1 &\n", 0o755)

	// Should be skipped: .sample file, non-executable file, binary executable
	writeHook(t, hooksDir, "pre-commit.sample", "#!/bin/sh\n.git/hooks/ctags\n", 0o755)
	writeHook(t, hooksDir, "post-merge", "#!/bin/sh\n.git/hooks/ctags\n", 0o644)
	writeHook(t, hooksDir, "binary-hook", "\x7fELF\x00\x00.git/hooks/post-merge\n", 0o755)

	findings, err := CheckHooksDir(hooksDir)
	if err != nil {
		t.Fatalf("CheckHooksDir failed: %v", err)
	}

	if len(findings) != 4 {
		t.Fatalf("got %d findings (%+v), want 4 (3 in ctags + 1 in post-rewrite)", len(findings), findings)
	}

	wantLines := []struct {
		file string
		line int
	}{
		{ctagsPath, 3},
		{ctagsPath, 4},
		{ctagsPath, 5},
		{rewritePath, 3},
	}
	for i, want := range wantLines {
		got := findings[i]
		if got.File != want.file || got.Line != want.line {
			t.Errorf("finding[%d] = (%s:%d), want (%s:%d)", i, got.File, got.Line, want.file, want.line)
		}
	}

	// Missing directory and non-directory paths (like /dev/null) return no findings and no error.
	if got, err := CheckHooksDir(filepath.Join(t.TempDir(), "does-not-exist")); err != nil || len(got) != 0 {
		t.Errorf("missing dir: got (%v, %v), want (nil, nil)", got, err)
	}
	if got, err := CheckHooksDir(os.DevNull); err != nil || len(got) != 0 {
		t.Errorf("devnull: got (%v, %v), want (nil, nil)", got, err)
	}
}

func TestInit_UnsafeHooksGuard(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("SubdirCloneBlockedByDefaultAndDoesNotMutate", func(t *testing.T) {
		cloneDir := testutil.SetupStandardClone(t, false)
		hookPath := writeHook(t, filepath.Join(cloneDir, ".git", "hooks"), "post-rewrite",
			"#!/bin/sh\ncase \"$1\" in\n  rebase) exec .git/hooks/post-merge ;;\nesac\n", 0o755)

		_, err := NewManager("").Init(ctx, cloneDir)
		if err == nil {
			t.Fatalf("expected Init to block on unsafe hooks, got nil")
		}
		var hooksErr *UnsafeHooksError
		if !errors.As(err, &hooksErr) {
			t.Fatalf("expected *UnsafeHooksError, got %T (%v)", err, err)
		}

		msg := err.Error()
		for _, want := range []string{
			hookPath + ":3:",
			"ENOTDIR",
			"git rev-parse --git-path hooks",
			"git rev-parse --git-dir",
			"--allow-unsafe-hooks",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("error message missing %q:\n%s", want, msg)
			}
		}

		// Verify repository was not mutated before blocking.
		if _, err := os.Stat(filepath.Join(cloneDir, ".worktrees")); !os.IsNotExist(err) {
			t.Errorf("expected .worktrees not to be created when blocked, got err=%v", err)
		}
		cfgBytes, _ := os.ReadFile(filepath.Join(cloneDir, ".git", "config"))
		if strings.Contains(string(cfgBytes), "[glen]") {
			t.Errorf("expected .git/config not to be modified when blocked:\n%s", string(cfgBytes))
		}
	})

	t.Run("SubdirCloneProceedsWithAllowUnsafeHooksAndReportsWarnings", func(t *testing.T) {
		cloneDir := testutil.SetupStandardClone(t, false)
		hookPath := writeHook(t, filepath.Join(cloneDir, ".git", "hooks"), "post-commit",
			"#!/bin/sh\n.git/hooks/ctags >/dev/null 2>&1 &\n", 0o755)

		res, err := NewManager("").InitWithOptions(ctx, cloneDir, InitOptions{AllowUnsafeHooks: true})
		if err != nil {
			t.Fatalf("InitWithOptions(AllowUnsafeHooks=true) failed: %v", err)
		}
		if res.Layout != LayoutSubdir {
			t.Errorf("Layout = %s, want %s", res.Layout, LayoutSubdir)
		}
		if !res.HookWarnings.HasFindings() {
			t.Fatalf("expected HookWarnings to be populated when bypassing unsafe hooks")
		}
		if files := res.HookWarnings.AffectedFiles(); len(files) != 1 || files[0] != hookPath {
			t.Errorf("AffectedFiles = %v, want [%s]", files, hookPath)
		}
	})

	t.Run("BareConversionBlockedBeforeMovingGitDir", func(t *testing.T) {
		cloneDir := testutil.SetupStandardClone(t, false)
		writeHook(t, filepath.Join(cloneDir, ".git", "hooks"), "post-checkout",
			"#!/bin/sh\n.git/hooks/ctags >/dev/null 2>&1 &\n", 0o755)

		_, err := NewManager("").InitWithOptions(ctx, cloneDir, InitOptions{Layout: LayoutBare})
		var hooksErr *UnsafeHooksError
		if !errors.As(err, &hooksErr) {
			t.Fatalf("expected *UnsafeHooksError, got %T (%v)", err, err)
		}

		// Verify .git was not moved to .bare.
		if info, statErr := os.Stat(filepath.Join(cloneDir, ".git")); statErr != nil || !info.IsDir() {
			t.Errorf("expected .git directory to remain intact after block, err=%v", statErr)
		}
		if _, statErr := os.Stat(filepath.Join(cloneDir, ".bare")); !os.IsNotExist(statErr) {
			t.Errorf("expected .bare not to be created after block, err=%v", statErr)
		}
	})

	t.Run("BareRepairBlockedByUnsafeHooksInBareDir", func(t *testing.T) {
		rootDir, bareDir, _ := testutil.SetupPureBareWorkspace(t)
		writeHook(t, filepath.Join(bareDir, "hooks"), "post-rewrite",
			"#!/bin/sh\nexec .git/hooks/post-merge\n", 0o755)

		_, err := NewManager("").Init(ctx, rootDir)
		var hooksErr *UnsafeHooksError
		if !errors.As(err, &hooksErr) {
			t.Fatalf("expected *UnsafeHooksError on bare repair, got %T (%v)", err, err)
		}
		if hooksErr.Report.Source != HookSourceRepoHooks {
			t.Errorf("Source = %q, want %q", hooksErr.Report.Source, HookSourceRepoHooks)
		}
	})

	t.Run("CoreHooksPathOverridesRepoHooks", func(t *testing.T) {
		// 1. Unsafe .git/hooks ignored when core.hooksPath points to a safe directory.
		cloneDir := testutil.SetupStandardClone(t, false)
		writeHook(t, filepath.Join(cloneDir, ".git", "hooks"), "post-rewrite",
			"#!/bin/sh\nexec .git/hooks/post-merge\n", 0o755)
		safeDir := filepath.Join(t.TempDir(), "safe-hooks")
		writeHook(t, safeDir, "post-rewrite",
			"#!/bin/sh\nhooks_dir=$(git rev-parse --git-path hooks) || exit 0\nexec \"$hooks_dir/post-merge\"\n", 0o755)
		testutil.RunGit(t, cloneDir, "config", "core.hooksPath", safeDir)

		if _, err := NewManager("").Init(ctx, cloneDir); err != nil {
			t.Fatalf("expected Init to succeed when core.hooksPath is safe, got: %v", err)
		}

		// 2. Relative core.hooksPath (.githooks) with unsafe hook blocks init.
		cloneDir2 := testutil.SetupStandardClone(t, false)
		relHook := writeHook(t, filepath.Join(cloneDir2, ".githooks"), "pre-commit",
			"#!/bin/sh\ncat .git/HEAD\n", 0o755)
		testutil.RunGit(t, cloneDir2, "config", "core.hooksPath", ".githooks")

		_, err := NewManager("").Init(ctx, cloneDir2)
		var hooksErr *UnsafeHooksError
		if !errors.As(err, &hooksErr) {
			t.Fatalf("expected *UnsafeHooksError for relative core.hooksPath, got %T (%v)", err, err)
		}
		if hooksErr.Report.Source != HookSourceCoreHooksPath {
			t.Errorf("Source = %q, want %q", hooksErr.Report.Source, HookSourceCoreHooksPath)
		}
		if len(hooksErr.Report.Findings) != 1 || hooksErr.Report.Findings[0].File != relHook {
			t.Errorf("Findings = %+v, want file %s", hooksErr.Report.Findings, relHook)
		}
	})

	t.Run("GreenfieldBlockedByTemplateDirSymlinkBeforeGitInit", func(t *testing.T) {
		realTmpl := filepath.Join(t.TempDir(), "dotfiles-template")
		writeHook(t, filepath.Join(realTmpl, "hooks"), "post-merge",
			"#!/bin/sh\n.git/hooks/ctags >/dev/null 2>&1 &\n", 0o755)

		linkTmpl := filepath.Join(t.TempDir(), "git_template")
		if err := os.Symlink(realTmpl, linkTmpl); err != nil {
			t.Fatalf("symlink template: %v", err)
		}

		globalCfg := filepath.Join(t.TempDir(), "gitconfig")
		if err := os.WriteFile(globalCfg, []byte("[init]\n\ttemplateDir = "+linkTmpl+"\n"), 0o644); err != nil {
			t.Fatalf("write global config: %v", err)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)

		emptyDir := testutil.SetupGreenfieldDirectory(t)
		_, err := NewManager("").Init(ctx, emptyDir)
		var hooksErr *UnsafeHooksError
		if !errors.As(err, &hooksErr) {
			t.Fatalf("expected *UnsafeHooksError from init.templateDir, got %T (%v)", err, err)
		}
		if hooksErr.Report.Source != HookSourceTemplateDir {
			t.Errorf("Source = %q, want %q", hooksErr.Report.Source, HookSourceTemplateDir)
		}
		if hooksErr.Report.ResolvedDir != filepath.Join(realTmpl, "hooks") {
			t.Errorf("ResolvedDir = %q, want %q", hooksErr.Report.ResolvedDir, filepath.Join(realTmpl, "hooks"))
		}
		if !strings.Contains(err.Error(), "Symlink target:") {
			t.Errorf("expected symlink target in error output:\n%s", err.Error())
		}

		// Verify emptyDir remained untouched (no .git created).
		entries, readErr := os.ReadDir(emptyDir)
		if readErr != nil || len(entries) != 0 {
			t.Errorf("expected greenfield dir to remain empty when blocked, got entries=%v err=%v", entries, readErr)
		}
	})

	t.Run("GreenfieldBlockedByGitTemplateDirEnv", func(t *testing.T) {
		tmplDir := filepath.Join(t.TempDir(), "env-template")
		writeHook(t, filepath.Join(tmplDir, "hooks"), "post-commit",
			"#!/bin/sh\n.git/hooks/ctags >/dev/null 2>&1 &\n", 0o755)
		t.Setenv("GIT_TEMPLATE_DIR", tmplDir)

		emptyDir := testutil.SetupGreenfieldDirectory(t)
		_, err := NewManager("").Init(ctx, emptyDir)
		var hooksErr *UnsafeHooksError
		if !errors.As(err, &hooksErr) {
			t.Fatalf("expected *UnsafeHooksError from GIT_TEMPLATE_DIR, got %T (%v)", err, err)
		}
		if hooksErr.Report.Source != HookSourceTemplateEnv {
			t.Errorf("Source = %q, want %q", hooksErr.Report.Source, HookSourceTemplateEnv)
		}
	})

	t.Run("ExistingRepoAlsoSurfacesAffectedTemplateDir", func(t *testing.T) {
		tmplDir := filepath.Join(t.TempDir(), "tmpl")
		tmplHook := writeHook(t, filepath.Join(tmplDir, "hooks"), "post-rewrite",
			"#!/bin/sh\nexec .git/hooks/post-merge\n", 0o755)
		globalCfg := filepath.Join(t.TempDir(), "gitconfig")
		if err := os.WriteFile(globalCfg, []byte("[init]\n\ttemplateDir = "+tmplDir+"\n"), 0o644); err != nil {
			t.Fatalf("write global config: %v", err)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)

		cloneDir := testutil.SetupStandardClone(t, false)
		writeHook(t, filepath.Join(cloneDir, ".git", "hooks"), "post-rewrite",
			"#!/bin/sh\nexec .git/hooks/post-merge\n", 0o755)

		_, err := NewManager("").Init(ctx, cloneDir)
		var hooksErr *UnsafeHooksError
		if !errors.As(err, &hooksErr) {
			t.Fatalf("expected *UnsafeHooksError, got %T (%v)", err, err)
		}
		if hooksErr.Report.TemplateHooksDir != filepath.Join(tmplDir, "hooks") {
			t.Errorf("TemplateHooksDir = %q, want %q", hooksErr.Report.TemplateHooksDir, filepath.Join(tmplDir, "hooks"))
		}
		if !strings.Contains(err.Error(), "Template source also affected:") || !strings.Contains(err.Error(), tmplHook) {
			t.Errorf("expected error to surface affected template dir and file %s:\n%s", tmplHook, err.Error())
		}
	})
}
