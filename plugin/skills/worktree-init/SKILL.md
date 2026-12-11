---
name: worktree-init
description: >-
  Initialize, convert, migrate, or repair a Git repository for a worktree-based
  workflow. Use when setting up a new repository, converting an existing clone,
  or repairing worktree pointers and locks.
---

# Repository Initialization & Conversion (`worktree-init`)

This skill initializes, converts, migrates, or repairs a Git repository for
isolated worktree development using either of Glen's layouts:

- **`subdir` (default):** standard `.git/` clone kept in-place +
  `.worktrees/<branch-name>/` (excluded in `.git/info/exclude`)
- **`bare` (`--layout=bare`):** `.bare/` + `.git` (`gitdir: ./.bare`) + `main/`
  - `<branch-name>/`

The default applies only to new or uninitialized repositories; existing
workspaces always keep their current layout.

______________________________________________________________________

## Safety Invariants

- **Dirty Working Copy Guard (`bare` Conversions Only)**: Converting an existing
  standard `.git/` clone or legacy `repo/` layout into `bare` moves working-tree
  files into `<root>/main/` and therefore requires a completely clean working
  tree (`git status --porcelain` empty) and zero active linked worktrees. If
  dirty files exist, either commit/stash first **or** run `glen init` (default
  `subdir`) to initialize in-place without moving any files.
- **Layout Preservation on Re-Init / Repair**: Running `glen init` or
  `glen repair` without `--layout` on an already-initialized workspace preserves
  its recorded `glen.layout` (`bare` or `subdir`) and repairs it in-place. An
  existing `.bare/` workspace is never converted to `subdir`.
- **Worktree-Unsafe Hook Guard**: Before modifying a repository (or cloning /
  initializing a new one), `glen init` and `glen repair` inspect the active
  hooks directory (`core.hooksPath`, `<git-dir>/hooks`, or `GIT_TEMPLATE_DIR` /
  `init.templateDir`) and refuse to proceed if any executable hook hardcodes
  relative `.git/...` paths (which fail with `Not a directory` in linked
  worktrees where `.git` is a `gitdir:` pointer file). Glen never rewrites user
  hooks automatically; fix the reported hook files (and template source, if
  flagged) using `git rev-parse --git-path hooks` / `--git-dir` /
  `--git-common-dir`, or pass `--allow-unsafe-hooks` to proceed anyway with a
  warning.

______________________________________________________________________

## Fast-Path Execution (`glen init`)

Initialization mutates `.bare/` or `.git/` metadata, so in a sandboxed terminal
run it with sandbox escalation:

```bash
# Clone a remote repository (`subdir` default, or `--layout=bare`)
glen init [--layout=bare|subdir] git@github.com:example-org/my-project.git

# Initialize, convert, migrate, or repair a local directory
glen init [target-dir]                   # subdir layout in-place (or repairs existing layout; works on dirty clones)
glen init --layout=bare [target-dir]     # bare layout (restructures a clean clone)

# Optional: Create or update <root>/<repo>.code-workspace with active worktree folders
glen init [--layout=bare|subdir] --vscode [target-dir-or-url]
```

To prefer `bare` globally whenever `--layout` is omitted, set:

```bash
git config --global glen.defaultLayout bare
```

______________________________________________________________________

## Initialization Scenarios

### Remote Git URL (`remote-clone`)

- **`subdir` (default):** Clones normally into `<target>`, configures
  `glen.layout = subdir` and `extensions.worktreeConfig = true`, creates
  `<target>/.worktrees`, and adds `/.worktrees/` to
  `<target>/.git/info/exclude`.
- **`bare` (`--layout=bare`):** Clones `--bare` into `<target>/.bare`, writes
  `gitdir: ./.bare` to `<target>/.git`, configures `glen.layout = bare` and
  per-worktree `core.bare`, attaches `<target>/<default-branch>`, and symlinks
  top-level agent configs (`.agents`, `.claude`, `AGENTS.md`, `GEMINI.md`,
  `CLAUDE.md`) at `<target>/`.

### Existing Standard `.git/` Clone (`clone-convert` / `subdir-init` / `subdir-repair`)

- **`subdir` (`glen init <dir>` on an unconfigured clone, or on a clone where
  `glen.layout = subdir` is already set):** Leaves all working files untouched
  (safe on dirty trees), repairs worktree pointers, sets `glen.layout = subdir`
  and ergonomic Git defaults, creates `.worktrees/`, adds `/.worktrees/` to
  `.git/info/exclude`, and prunes stale locks.
- **`bare` (`glen init --layout=bare <dir>` on unconfigured clean clone):**
  Verifies zero linked worktrees and clean `git status --porcelain`, moves
  `.git` to `.bare`, writes root `.git` pointer, attaches `<dir>/<branch>`, and
  syncs root agent config symlinks.

### Existing `bare` Workspace Repair (`bare-repair`)

When `<target>/.bare` exists: restores `<target>/.git` (`gitdir: ./.bare`), runs
`git worktree repair`, enforces `glen.layout = bare`,
`extensions.worktreeConfig`, per-worktree `core.bare`, and
`remote.origin.fetch`, prunes expired locks, and refreshes root agent symlinks
and any existing `.code-workspace` file.

### Legacy Sibling Layout Migration (`legacy-migrate`)

When `<target>/repo/.git` exists: verifies `<target>/repo` is clean, migrates
`repo/.git` to `<target>/.bare` (`glen.layout = bare`), attaches
`<target>/main`, prunes stale metadata, and syncs root agent links.

### Greenfield Directory (`greenfield`)

When `<target>` does not exist or is empty: initializes either a standard clone
(`subdir` default: `.git/` + `.worktrees/` + `.git/info/exclude` + initial
commit) or, with `--layout=bare`, a `bare` workspace (`.bare/` + `.git` +
`main/` + initial commit).

______________________________________________________________________

## Verification Steps

After running `glen init` or `glen repair`:

1. Run `glen list -C <target-dir>` and confirm `Layout:` reports `bare` or
   `subdir` (not `uninitialized`).
1. For **`bare`**: confirm `<target-dir>/.git` contains `gitdir: ./.bare`,
   `git --git-dir=<target-dir>/.bare config --get glen.layout` returns `bare`,
   and `git -C <target-dir>/main status` is clean.
1. For **`subdir`**: confirm `git -C <target-dir> config --get glen.layout`
   returns `subdir`, `<target-dir>/.git/info/exclude` contains `/.worktrees/`,
   and `git -C <target-dir> status --porcelain` does not show `.worktrees/`.
