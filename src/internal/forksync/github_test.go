package forksync

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecodeConcatenatedJSONArrays(t *testing.T) {
	type item struct {
		Name string `json:"name"`
	}

	t.Run("Empty", func(t *testing.T) {
		got, err := decodeConcatenatedJSONArrays[item]("  \n ")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %d items, want 0", len(got))
		}
	})

	t.Run("SinglePage", func(t *testing.T) {
		got, err := decodeConcatenatedJSONArrays[item](`[{"name":"a"},{"name":"b"}]`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 || got[0].Name != "a" || got[1].Name != "b" {
			t.Errorf("got %+v, want [a b]", got)
		}
	})

	t.Run("ConcatenatedPages", func(t *testing.T) {
		got, err := decodeConcatenatedJSONArrays[item](`[{"name":"a"}][{"name":"b"},{"name":"c"}]`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 3 || got[0].Name != "a" || got[1].Name != "b" || got[2].Name != "c" {
			t.Errorf("got %+v, want [a b c]", got)
		}
	})

	t.Run("Malformed", func(t *testing.T) {
		if _, err := decodeConcatenatedJSONArrays[item](`[{"name":"a"}][not-json`); err == nil {
			t.Fatalf("expected error on malformed JSON")
		}
	})
}

func TestGHClient_WithFakeBinary(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "gh.log")
	fakeGH := filepath.Join(dir, "gh")

	script := `#!/bin/bash
set -euo pipefail
echo "HOST=${GH_HOST:-} PROMPT=${GH_PROMPT_DISABLED:-} ARGS=$*" >> "$FAKE_GH_LOG"

case "$*" in
  "api repos/example-org/demo")
    echo '{"default_branch":"main"}'
    ;;
  "api repos/example-user/demo/branches/feat/existing")
    echo '{"name":"feat/existing","protected":false,"commit":{"sha":"1111111111111111111111111111111111111111"}}'
    ;;
  "api repos/example-user/demo/branches/feat/missing")
    echo '{"message":"Branch not found","status":"404"}' >&2
    exit 1
    ;;
  "api --paginate repos/example-user/demo/branches?per_page=100")
    printf '[{"name":"main","protected":true,"commit":{"sha":"aaaa"}}][{"name":"docs/guide","protected":false,"commit":{"sha":"bbbb"}}]\n'
    ;;
  "api --paginate repos/example-org/demo/pulls?state=all&head=example-user%3Adocs%2Fguide&per_page=100")
    cat <<'JSON'
[
  {
    "number": 7,
    "state": "closed",
    "merged_at": "2026-12-10T17:42:01Z",
    "html_url": "https://github.com/example-org/demo/pull/7",
    "head": {
      "ref": "docs/guide",
      "sha": "bbbb",
      "repo": {"full_name": "example-user/demo"}
    },
    "base": {"ref": "main"}
  },
  {
    "number": 6,
    "state": "closed",
    "merged_at": null,
    "html_url": "https://github.com/example-org/demo/pull/6",
    "head": {
      "ref": "docs/guide",
      "sha": "cccc",
      "repo": null
    },
    "base": {"ref": "main"}
  }
]
JSON
    ;;
  "repo sync example-user/demo --source example-org/demo --branch main")
    echo "Synced"
    ;;
  "api -X DELETE repos/example-user/demo/git/refs/heads/docs/guide")
    exit 0
    ;;
  "api -X DELETE repos/example-user/demo/git/refs/heads/docs/already-gone")
    echo "gh: Reference does not exist (HTTP 422)" >&2
    exit 1
    ;;
  "api -X DELETE repos/example-user/demo/git/refs/heads/docs/forbidden")
    echo "gh: Resource not accessible by integration (HTTP 403)" >&2
    exit 1
    ;;
  *)
    echo "unexpected fake gh invocation: $*" >&2
    exit 1
    ;;
esac
`
	if err := os.WriteFile(fakeGH, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}
	t.Setenv("FAKE_GH_LOG", logFile)

	client := &GHClient{
		Bin:            fakeGH,
		CommandTimeout: 10 * time.Second,
		SyncTimeout:    10 * time.Second,
	}
	ctx := context.Background()
	upstream := RepoSlug{Host: "github.com", Owner: "example-org", Name: "demo"}
	fork := RepoSlug{Host: "github.com", Owner: "example-user", Name: "demo"}

	def, err := client.DefaultBranch(ctx, upstream)
	if err != nil || def != "main" {
		t.Fatalf("DefaultBranch = (%q, %v), want (\"main\", nil)", def, err)
	}

	rb, ok, err := client.GetBranch(ctx, fork, "feat/existing")
	if err != nil || !ok || rb.SHA != "1111111111111111111111111111111111111111" {
		t.Fatalf("GetBranch(existing) = (%+v, %v, %v)", rb, ok, err)
	}

	_, ok, err = client.GetBranch(ctx, fork, "feat/missing")
	if err != nil || ok {
		t.Fatalf("GetBranch(missing) = (_, %v, %v), want (false, nil)", ok, err)
	}

	branches, err := client.ListBranches(ctx, fork)
	if err != nil {
		t.Fatalf("ListBranches failed: %v", err)
	}
	if len(branches) != 2 || branches[0].Name != "main" || !branches[0].Protected || branches[1].Name != "docs/guide" {
		t.Fatalf("ListBranches = %+v", branches)
	}

	prs, err := client.ListPullsForHead(ctx, upstream, fork.Owner, "docs/guide")
	if err != nil {
		t.Fatalf("ListPullsForHead failed: %v", err)
	}
	if len(prs) != 2 || prs[0].Number != 7 || !prs[0].IsMerged() || prs[0].HeadRepoFullName != "example-user/demo" {
		t.Fatalf("ListPullsForHead[0] = %+v", prs)
	}
	if prs[1].HeadRepoFullName != "" || prs[1].IsMerged() {
		t.Fatalf("ListPullsForHead[1] (nil head.repo) = %+v", prs[1])
	}

	// Enterprise host should propagate GH_HOST.
	entFork := RepoSlug{Host: "github.enterprise.local", Owner: "example-user", Name: "demo"}
	entUp := RepoSlug{Host: "github.enterprise.local", Owner: "example-org", Name: "demo"}
	if err := client.RepoSync(ctx, entFork, entUp, "main"); err != nil {
		t.Fatalf("RepoSync failed: %v", err)
	}

	alreadyGone, err := client.DeleteBranch(ctx, fork, "docs/guide")
	if err != nil || alreadyGone {
		t.Fatalf("DeleteBranch(docs/guide) = (%v, %v), want (false, nil)", alreadyGone, err)
	}

	alreadyGone, err = client.DeleteBranch(ctx, fork, "docs/already-gone")
	if err != nil || !alreadyGone {
		t.Fatalf("DeleteBranch(already-gone) = (%v, %v), want (true, nil)", alreadyGone, err)
	}

	if _, err := client.DeleteBranch(ctx, fork, "docs/forbidden"); err == nil {
		t.Fatalf("DeleteBranch(forbidden) expected error, got nil")
	}

	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read gh log: %v", err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, "HOST=github.enterprise.local PROMPT=1 ARGS=repo sync example-user/demo --source example-org/demo --branch main") {
		t.Errorf("expected GH_HOST and non-forced repo sync in log:\n%s", logText)
	}
	if strings.Contains(logText, "--force") {
		t.Errorf("unexpected --force in gh log:\n%s", logText)
	}
}
