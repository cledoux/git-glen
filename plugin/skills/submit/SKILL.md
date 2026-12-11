---
name: submit
description: >-
  Merge approved pull requests, synchronize upstream branches, and clean up
  local and remote feature branches.
---

# Pull Request Submission & Cleanup Workflow

Merge approved pull requests, verify CI and review approvals, synchronize the
default branch (`main` / `trunk`), and clean up local and remote feature
worktrees and branches.

______________________________________________________________________

## Core Invariants & Multi-Agent Safety Rules

1. **Strict Single-PR Scoping**: `submit` MUST strictly submit the single pull
   request corresponding to the current working branch
   (`git -C <worktree-path> branch --show-current`).
1. **Never Merge Unowned PRs**: In multi-agent or multi-branch repositories,
   NEVER scan `gh pr list` to discover and merge other open pull requests. Each
   agent session owns exactly ONE feature branch/PR.
1. **No Autonomous Stacked Merges**: Never autonomously merge multiple PRs in a
   single invocation unless the user explicitly passes multiple PR numbers
   (e.g., `/submit #83 #85`).
1. **Isolated Worktree Cleanup**: Only delete the local branch and worktree
   corresponding strictly to the merged branch (`<root>/<branch-name>` in `bare`
   or `<repo>/.worktrees/<branch-name>` in `subdir`). NEVER touch or delete
   adjacent peer worktrees.

______________________________________________________________________

## Workflow Steps

### Step 1: Active Branch & PR Discovery

1. Discover repository topology and VCS markers (`bare` `.bare/` + `main/`,
   `subdir` `.git/` + `.worktrees/`, standard `.git/` clone, `.jj`, or `.hg`).
1. Identify the active branch in the target worktree:
   ```bash
   git -C <worktree-path> branch --show-current
   ```
   If on `main` or `trunk` without a branch or PR argument, **STOP** and ask the
   user which specific PR or branch to submit.
1. Look up the PR associated strictly with the active branch:
   ```bash
   gh pr view "<branch-name>" --json number,title,state,reviewDecision,mergeable,headRefName
   ```
   Verify that `headRefName` matches `<branch-name>`.

______________________________________________________________________

### Step 2: Pre-Merge Verification & Readiness Checks

Before initiating merge:

1. **CI / Presubmit Status**:
   - Check status of automated checks: `gh pr checks "<branch-name>"`
   - Verify all required CI checks have passed.
   - If checks are pending or failing, **STOP** and inform the user before
     attempting to merge.
1. **Review Approvals**:
   - Verify review approval status
     (`gh pr view "<branch-name>" --json reviewDecision,reviews`).
   - If changes are requested or required approvals are missing, warn the user
     and request confirmation.
1. **Working Tree Cleanliness**:
   - Run `git -C <worktree-path> status -uall`.
   - Ensure the working tree is clean with no uncommitted or untracked changes.
   - If uncommitted changes exist, **STOP** and ask the user how to handle them.

______________________________________________________________________

### Step 3: Execute PR Merge (CLI-First)

1. **Ensure Remote Branch Auto-Deletion (Direct Repos)**:

   - On non-fork repositories where you have admin access, verify that
     `delete_branch_on_merge` is enabled:
     ```bash
     gh repo edit --delete-branch-on-merge
     ```
   - Enabling this setting ensures GitHub automatically deletes the remote
     branch server-side on PR merge, avoiding local worktree checkout
     collisions.
   - On fork workflows (`origin` = personal fork, `upstream` = canonical repo),
     upstream's `delete_branch_on_merge` does not delete fork branches;
     `glen sync` in Step 4 cleans up the merged fork branch automatically.

1. **Merge the Pull Request via GitHub CLI**:

   - Prefer command-line tools over web UIs.
   - Execute merge **without** `--delete-branch` (which triggers local
     `git checkout main` errors when `main` is checked out in `<root>/main/`):
     - Squash merge: `gh pr merge <pr-number> --squash`
     - Rebase merge: `gh pr merge <pr-number> --rebase`
   - Default to `--squash` or `--rebase` to preserve a clean, linear Git history
     on `main`. Avoid merge commits unless explicitly mandated by repository
     policy.
   - **Stacked PRs & Async Merge API**: When merging a PR that is part of a
     stack (where another open PR targets this PR's branch, or this PR was part
     of a stack), standard `gh pr merge` may fail with GraphQL / HTTP 403 errors
     (`PullRequest.isInMergeQueue` or branch restriction errors):
     - Use GitHub's asynchronous merge REST API fallback:
       ```bash
       gh api -X PUT /repos/<owner>/<repo>/pulls/<pr-number>/merge-async \
           -f merge_method=squash \
           -f merge_action=direct_merge
       ```
     - Poll merge status until complete:
       ```bash
       gh pr view <pr-number> --json state,mergedAt
       ```
     - If any downstream open PR in the stack was targeting the just-merged
       branch, retarget its base branch to the default branch before or after
       merging so it isn't orphaned or auto-closed:
       ```bash
       gh pr edit <next-pr-number> --base <default-branch>
       ```
   - **Remote Branch Deletion Fallback**: `glen sync` in Step 4 automatically
     deletes the merged remote or fork branch when its tip matches the merged PR
     head. Only use manual deletion as a fallback on non-GitHub remotes:
     ```bash
     git -C <default-worktree> push origin --delete "<branch-name>"
     ```

1. **Merge Conflict Handling**:

   - If the merge fails due to remote conflicts, **STOP** and present
     conflict-resolution options to the user.

______________________________________________________________________

### Step 4: Upstream Synchronization & Local Worktree / Branch Cleanup

1. **Synchronize and clean up with `glen sync` (default for GitHub repos)**:
   - Run `glen sync` against the workspace root (`<root>` in `bare`, `<repo>` in
     `subdir` or standard clones):
     ```bash
     glen sync -C <workspace-root>
     ```
   - `glen sync` handles both fork workflows (`origin` + `upstream`) and
     single-remote repositories (`origin` only):
     - Fast-forwards the local default branch from `upstream` when configured,
       otherwise from `origin` (never force-resets).
     - Syncs the fork's default branch via `gh repo sync` when an `upstream`
       remote exists.
     - Deletes the merged remote/fork branch if still present and removes the
       clean local feature worktree and branch (while leaving open, unmerged,
       dirty, or unpushed peer worktrees untouched).
   - If you are on a standard single-worktree clone where the merged branch is
     currently checked out in `<repo>`, switch to the default branch first
     (`git -C <repo> checkout <default-branch>`) so `glen sync` can fast-forward
     it and remove the merged local branch.
1. **Manual fallback (non-GitHub remotes, or if GitHub merge status lags)**:
   - Choose `upstream` if that remote exists
     (`git -C <workspace-root> remote get-url upstream`), otherwise `origin`.
   - In a `glen` worktree layout (`bare` or `subdir`):
     ```bash
     git -C <default-worktree> pull --ff-only <upstream-or-origin> <default-branch>
     glen remove "<branch-name>" -C <workspace-root>
     ```
   - In a standard single-worktree clone:
     ```bash
     git checkout <default-branch>
     git pull --ff-only <upstream-or-origin> <default-branch>
     git branch -D "<branch-name>"
     git fetch --prune origin
     ```

______________________________________________________________________

### Step 5: Final Verification & Summary

1. Verify clean repository and worktree status:
   - `git -C <default-worktree> status`
   - `git -C <default-worktree> log -n 3 --oneline`
   - `glen list -C <workspace-root>`
1. Present a concise completion summary to the user:
   - Merged PR URL, number, and title
   - Merge strategy used (e.g., Squash & Merge)
   - Local feature worktree and branch deleted (and fork synced if applicable)
   - Current commit on the default branch
