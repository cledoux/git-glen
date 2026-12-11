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

	"git-glen/internal/forksync"
	"git-glen/internal/testutil"
	"git-glen/worktree"
)

// installFakeGH writes a fake `gh` executable in a temp dir, prepends that dir
// to PATH, and backs GitHub API calls with local bare repositories and a PR
// fixture JSON map.
func installFakeGH(t *testing.T, forkBare, upstreamBare, prJSON string, failSync bool) {
	t.Helper()
	binDir := t.TempDir()
	prFile := filepath.Join(binDir, "prs.json")
	if err := os.WriteFile(prFile, []byte(prJSON), 0o644); err != nil {
		t.Fatalf("write prs.json: %v", err)
	}

	syncBehavior := `git --git-dir="$FAKE_FORK_BARE" fetch "$FAKE_UPSTREAM_BARE" "refs/heads/$branch:refs/heads/$branch" >/dev/null 2>&1`
	if failSync {
		syncBehavior = `echo "can't sync because destination diverged; use --force" >&2; exit 1`
	}

	script := `#!/bin/bash
set -euo pipefail

list_branches_json() {
  local bare="$1"
  local first=1
  printf '['
  while IFS=$'\t' read -r name sha; do
    [[ -z "$name" ]] && continue
    if [[ $first -eq 0 ]]; then printf ','; fi
    first=0
    printf '{"name":"%s","protected":false,"commit":{"sha":"%s"}}' "$name" "$sha"
  done < <(git --git-dir="$bare" for-each-ref --format='%(refname:short)	%(objectname)' refs/heads/)
  printf ']\n'
}

get_branch_json() {
  local bare="$1"
  local branch="$2"
  if sha=$(git --git-dir="$bare" rev-parse --verify "refs/heads/$branch" 2>/dev/null); then
    printf '{"name":"%s","protected":false,"commit":{"sha":"%s"}}\n' "$branch" "$sha"
  else
    echo '{"message":"Branch not found","status":"404"}' >&2
    exit 1
  fi
}

cmd="${1:-}"
shift || true

case "$cmd" in
  repo)
    sub="${1:-}"
    shift || true
    if [[ "$sub" != "sync" ]]; then
      echo "unexpected gh repo subcommand: $sub" >&2
      exit 1
    fi
    branch="main"
    while [[ $# -gt 0 ]]; do
      case "$1" in
        --branch|-b) branch="$2"; shift 2 ;;
        --source|-s) shift 2 ;;
        *) shift ;;
      esac
    done
    ` + syncBehavior + `
    ;;
  api)
    method="GET"
    while [[ $# -gt 0 ]]; do
      case "$1" in
        --paginate) shift ;;
        -X) method="$2"; shift 2 ;;
        *) endpoint="$1"; shift ;;
      esac
    done
    if [[ "$method" == "DELETE" ]]; then
      # repos/<owner>/<repo>/git/refs/heads/<branch>
      branch="${endpoint#repos/*/*/git/refs/heads/}"
      if git --git-dir="$FAKE_FORK_BARE" rev-parse --verify "refs/heads/$branch" >/dev/null 2>&1; then
        git --git-dir="$FAKE_FORK_BARE" update-ref -d "refs/heads/$branch"
        exit 0
      fi
      echo "gh: Reference does not exist (HTTP 422)" >&2
      exit 1
    fi
    case "$endpoint" in
      repos/example-org/demo|repos/example-user/demo)
        echo '{"default_branch":"main"}'
        ;;
      repos/example-user/demo/branches\?per_page=100)
        list_branches_json "$FAKE_FORK_BARE"
        ;;
      repos/example-org/demo/branches/*)
        branch="${endpoint#repos/example-org/demo/branches/}"
        get_branch_json "$FAKE_UPSTREAM_BARE" "$branch"
        ;;
      repos/example-user/demo/branches/*)
        branch="${endpoint#repos/example-user/demo/branches/}"
        get_branch_json "$FAKE_FORK_BARE" "$branch"
        ;;
      repos/*/pulls\?*)
        # Extract URL-decoded head=<owner>:<branch> using python3 or bash replacement
        head_enc="${endpoint#*head=}"
        head_enc="${head_enc%%&*}"
        head_dec="${head_enc//%3A/:}"
        head_dec="${head_dec//%2F//}"
        python3 - "$FAKE_PRS_JSON" "$head_dec" <<'PY'
import json, sys
data = json.load(open(sys.argv[1]))
print(json.dumps(data.get(sys.argv[2], [])))
PY
        ;;
      *)
        echo "unexpected fake gh api endpoint: $endpoint" >&2
        exit 1
        ;;
    esac
    ;;
  *)
    echo "unexpected fake gh command: $cmd $*" >&2
    exit 1
    ;;
esac
`
	fakeGH := filepath.Join(binDir, "gh")
	if err := os.WriteFile(fakeGH, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}
	t.Setenv("FAKE_FORK_BARE", forkBare)
	t.Setenv("FAKE_UPSTREAM_BARE", upstreamBare)
	t.Setenv("FAKE_PRS_JSON", prFile)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestRunGlenCommand_Sync_ForkWorkflow(t *testing.T) {
	tmp := t.TempDir()
	upstreamBare := filepath.Join(tmp, "upstream.bare")
	forkBare := filepath.Join(tmp, "fork.bare")
	repoDir := filepath.Join(tmp, "demo")
	globalCfg := filepath.Join(tmp, "gitconfig")

	cfgContent := "" +
		"[user]\n\tname = Test User\n\temail = test@example.com\n" +
		"[url \"" + upstreamBare + "\"]\n\tinsteadOf = git@github.com:example-org/demo.git\n" +
		"[url \"" + forkBare + "\"]\n\tinsteadOf = git@github.com:example-user/demo.git\n"
	if err := os.WriteFile(globalCfg, []byte(cfgContent), 0o644); err != nil {
		t.Fatalf("write gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEMPLATE_DIR", "")

	seed := testutil.SetupStandardClone(t, false)
	testutil.RunGit(t, tmp, "init", "--bare", "-b", "main", upstreamBare)
	testutil.RunGit(t, seed, "remote", "add", "upstream", upstreamBare)
	testutil.RunGit(t, seed, "push", "upstream", "main")
	testutil.RunGit(t, tmp, "clone", "--bare", upstreamBare, forkBare)

	testutil.RunGit(t, tmp, "clone", "git@github.com:example-user/demo.git", repoDir)
	testutil.RunGit(t, repoDir, "remote", "add", "upstream", "git@github.com:example-org/demo.git")
	testutil.RunGit(t, repoDir, "fetch", "upstream")
	testutil.RunGit(t, repoDir, "branch", "--set-upstream-to=upstream/main", "main")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := worktree.NewManager("").InitWithOptions(ctx, repoDir, worktree.InitOptions{Layout: worktree.LayoutSubdir}); err != nil {
		t.Fatalf("glen init: %v", err)
	}

	mgr := worktree.NewManager(filepath.Join(repoDir, ".git"))
	wtMerged, _, err := mgr.CreateWorktree(ctx, "feat/merged-cli", "main", "", "")
	if err != nil {
		t.Fatalf("CreateWorktree merged: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtMerged, "m.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatalf("write m.txt: %v", err)
	}
	testutil.RunGit(t, wtMerged, "add", "m.txt")
	testutil.RunGit(t, wtMerged, "commit", "-m", "feat merged")
	shaMerged := testutil.RunGit(t, wtMerged, "rev-parse", "HEAD")
	testutil.RunGit(t, wtMerged, "push", "-u", "origin", "feat/merged-cli")

	wtOpen, _, err := mgr.CreateWorktree(ctx, "docs/open-cli", "main", "", "")
	if err != nil {
		t.Fatalf("CreateWorktree open: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtOpen, "o.txt"), []byte("open\n"), 0o644); err != nil {
		t.Fatalf("write o.txt: %v", err)
	}
	testutil.RunGit(t, wtOpen, "add", "o.txt")
	testutil.RunGit(t, wtOpen, "commit", "-m", "docs open")
	shaOpen := testutil.RunGit(t, wtOpen, "rev-parse", "HEAD")
	testutil.RunGit(t, wtOpen, "push", "-u", "origin", "docs/open-cli")

	// Advance upstream main.
	if err := os.WriteFile(filepath.Join(seed, "squashed.txt"), []byte("merged\n"), 0o644); err != nil {
		t.Fatalf("write squashed: %v", err)
	}
	testutil.RunGit(t, seed, "add", "squashed.txt")
	testutil.RunGit(t, seed, "commit", "-m", "squash commit")
	testutil.RunGit(t, seed, "push", "upstream", "main")
	newUpstreamSHA := testutil.RunGit(t, seed, "rev-parse", "HEAD")

	prMap := map[string][]map[string]any{
		"example-user:feat/merged-cli": {
			{
				"number":    2,
				"state":     "closed",
				"merged_at": "2026-12-10T17:00:00Z",
				"html_url":  "https://github.com/example-org/demo/pull/2",
				"head": map[string]any{
					"ref":  "feat/merged-cli",
					"sha":  shaMerged,
					"repo": map[string]any{"full_name": "example-user/demo"},
				},
				"base": map[string]any{"ref": "main"},
			},
		},
		"example-user:docs/open-cli": {
			{
				"number":    10,
				"state":     "open",
				"merged_at": nil,
				"html_url":  "https://github.com/example-org/demo/pull/10",
				"head": map[string]any{
					"ref":  "docs/open-cli",
					"sha":  shaOpen,
					"repo": map[string]any{"full_name": "example-user/demo"},
				},
				"base": map[string]any{"ref": "main"},
			},
		},
	}
	prBytes, err := json.Marshal(prMap)
	if err != nil {
		t.Fatalf("marshal prs: %v", err)
	}
	installFakeGH(t, forkBare, upstreamBare, string(prBytes), false)

	// 1. --dry-run prints plan without mutating anything.
	var stdout, stderr bytes.Buffer
	code := RunGlenCommand(ctx, []string{"sync", "--dry-run", "-C", repoDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen sync --dry-run exited %d (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "=== Glen Sync (dry-run): demo (fork) ===") || !strings.Contains(stdout.String(), "Would clean (1):") {
		t.Errorf("unexpected dry-run stdout:\n%s", stdout.String())
	}
	if _, err := os.Stat(wtMerged); err != nil {
		t.Errorf("dry-run must not remove %s: %v", wtMerged, err)
	}

	// 2. Live sync cleans merged branch and keeps open PR branch.
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"sync", "-C", repoDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen sync exited %d (stderr: %s, stdout: %s)", code, stderr.String(), stdout.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"=== Glen Sync: demo (fork) ===",
		"Local main:    fast-forwarded",
		"Fork main:     synced",
		"Cleaned (1):",
		"feat/merged-cli",
		"Kept (1):",
		"docs/open-cli",
		"open PR #10",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	if got := testutil.RunGit(t, repoDir, "rev-parse", "main"); got != newUpstreamSHA {
		t.Errorf("local main = %s, want %s", got, newUpstreamSHA)
	}
	if _, err := os.Stat(wtMerged); !os.IsNotExist(err) {
		t.Errorf("expected merged worktree %s to be removed", wtMerged)
	}
	if _, err := os.Stat(wtOpen); err != nil {
		t.Errorf("expected open worktree %s to be preserved", wtOpen)
	}

	// 3. Re-running with --json shows up_to_date and valid JSON envelope.
	stdout.Reset()
	stderr.Reset()
	code = RunGlenCommand(ctx, []string{"sync", "--json", "-C", repoDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen sync --json exited %d (stderr: %s)", code, stderr.String())
	}
	var parsed forksync.Report
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal sync JSON: %v (raw: %s)", err, stdout.String())
	}
	if parsed.LocalMain.Status != "up_to_date" || parsed.ForkMain == nil || parsed.ForkMain.Status != "up_to_date" {
		t.Errorf("expected up_to_date on second run, got %+v", parsed)
	}
}

func TestRunGlenCommand_Sync_DivergedForkExitsOne(t *testing.T) {
	tmp := t.TempDir()
	upstreamBare := filepath.Join(tmp, "upstream.bare")
	forkBare := filepath.Join(tmp, "fork.bare")
	repoDir := filepath.Join(tmp, "demo")
	globalCfg := filepath.Join(tmp, "gitconfig")

	cfgContent := "" +
		"[user]\n\tname = Test User\n\temail = test@example.com\n" +
		"[url \"" + upstreamBare + "\"]\n\tinsteadOf = git@github.com:example-org/demo.git\n" +
		"[url \"" + forkBare + "\"]\n\tinsteadOf = git@github.com:example-user/demo.git\n"
	if err := os.WriteFile(globalCfg, []byte(cfgContent), 0o644); err != nil {
		t.Fatalf("write gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEMPLATE_DIR", "")

	seed := testutil.SetupStandardClone(t, false)
	testutil.RunGit(t, tmp, "init", "--bare", "-b", "main", upstreamBare)
	testutil.RunGit(t, seed, "remote", "add", "upstream", upstreamBare)
	testutil.RunGit(t, seed, "push", "upstream", "main")
	testutil.RunGit(t, tmp, "clone", "--bare", upstreamBare, forkBare)

	testutil.RunGit(t, tmp, "clone", "git@github.com:example-user/demo.git", repoDir)
	testutil.RunGit(t, repoDir, "remote", "add", "upstream", "git@github.com:example-org/demo.git")
	testutil.RunGit(t, repoDir, "fetch", "upstream")

	// Advance upstream main so gh repo sync gets invoked and fails.
	if err := os.WriteFile(filepath.Join(seed, "up.txt"), []byte("up\n"), 0o644); err != nil {
		t.Fatalf("write up.txt: %v", err)
	}
	testutil.RunGit(t, seed, "add", "up.txt")
	testutil.RunGit(t, seed, "commit", "-m", "advance upstream")
	testutil.RunGit(t, seed, "push", "upstream", "main")

	installFakeGH(t, forkBare, upstreamBare, "{}", true)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code := RunGlenCommand(ctx, []string{"sync", "-C", repoDir}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("expected exit code 1 when fork sync fails, got %d (stdout: %s, stderr: %s)", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Fork main:     error") {
		t.Errorf("expected Fork main error in stdout:\n%s", stdout.String())
	}
}

func TestRunGlenCommand_Sync_SingleRemote(t *testing.T) {
	tmp := t.TempDir()
	originBare := filepath.Join(tmp, "origin.bare")
	repoDir := filepath.Join(tmp, "demo")
	globalCfg := filepath.Join(tmp, "gitconfig")

	cfgContent := "" +
		"[user]\n\tname = Test User\n\temail = test@example.com\n" +
		"[url \"" + originBare + "\"]\n\tinsteadOf = git@github.com:example-user/demo.git\n"
	if err := os.WriteFile(globalCfg, []byte(cfgContent), 0o644); err != nil {
		t.Fatalf("write gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEMPLATE_DIR", "")

	seed := testutil.SetupStandardClone(t, false)
	testutil.RunGit(t, tmp, "init", "--bare", "-b", "main", originBare)
	testutil.RunGit(t, seed, "remote", "add", "origin", originBare)
	testutil.RunGit(t, seed, "push", "origin", "main")

	testutil.RunGit(t, tmp, "clone", "git@github.com:example-user/demo.git", repoDir)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := worktree.NewManager("").InitWithOptions(ctx, repoDir, worktree.InitOptions{Layout: worktree.LayoutSubdir}); err != nil {
		t.Fatalf("glen init: %v", err)
	}

	mgr := worktree.NewManager(filepath.Join(repoDir, ".git"))
	wtMerged, _, err := mgr.CreateWorktree(ctx, "feat/merged-single", "main", "", "")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtMerged, "s.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatalf("write s.txt: %v", err)
	}
	testutil.RunGit(t, wtMerged, "add", "s.txt")
	testutil.RunGit(t, wtMerged, "commit", "-m", "single-remote PR commit")
	shaMerged := testutil.RunGit(t, wtMerged, "rev-parse", "HEAD")

	// Simulate delete_branch_on_merge: branch is not on origin, only locally.
	if err := os.WriteFile(filepath.Join(seed, "s.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatalf("write seed s.txt: %v", err)
	}
	testutil.RunGit(t, seed, "add", "s.txt")
	testutil.RunGit(t, seed, "commit", "-m", "squash merge on origin")
	testutil.RunGit(t, seed, "push", "origin", "main")

	prMap := map[string][]map[string]any{
		"example-user:feat/merged-single": {
			{
				"number":    4,
				"state":     "closed",
				"merged_at": "2026-12-10T18:00:00Z",
				"html_url":  "https://github.com/example-user/demo/pull/4",
				"head": map[string]any{
					"ref":  "feat/merged-single",
					"sha":  shaMerged,
					"repo": map[string]any{"full_name": "example-user/demo"},
				},
				"base": map[string]any{"ref": "main"},
			},
		},
	}
	prBytes, err := json.Marshal(prMap)
	if err != nil {
		t.Fatalf("marshal prs: %v", err)
	}
	installFakeGH(t, originBare, originBare, string(prBytes), false)

	var stdout, stderr bytes.Buffer
	code := RunGlenCommand(ctx, []string{"sync", "-C", repoDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("glen sync single-remote exited %d (stderr: %s, stdout: %s)", code, stderr.String(), stdout.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"=== Glen Sync: demo (single-remote) ===",
		"Local main:    fast-forwarded",
		"Cleaned (1):",
		"feat/merged-single",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Fork main:") {
		t.Errorf("single-remote output must not include Fork main:\n%s", out)
	}
	if _, err := os.Stat(wtMerged); !os.IsNotExist(err) {
		t.Errorf("expected merged local orphan worktree %s to be removed", wtMerged)
	}
}

func TestRunGlenCommand_Sync_UsageError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code := RunGlenCommand(ctx, []string{"sync", "unexpected-arg"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "unexpected arguments") {
		t.Fatalf("got code=%d stderr=%q, want code 2 and unexpected arguments", code, stderr.String())
	}
}
