---
name: retro
description: Conduct a structured end-of-session retrospective, persist durable context, and audit skill improvements.
---

# Session Retrospective & Knowledge Capture Workflow

Use this skill when `/retro` is invoked to conduct an end-of-session
retrospective, review trajectory successes and friction points, audit installed
skills for potential improvements, propose durable context updates, and verify a
clean repository state before clearing session context.

______________________________________________________________________

## Retrospective Phases

### Phase 1: Trajectory & Deliverables Review

1. **Review Session Outcomes**:
   - Summarize the concrete deliverables, code modifications, and architectural
     decisions completed during the session.
1. **Review Conversations & PR Review Comments**:
   - Inspect code review conversations and discussions across GitHub PR comments
     (`gh api repos/<owner>/<repo>/pulls/<pr>/comments`), inline review threads,
     or issue discussions.
   - Capture reviewer feedback, design discussions, and debate threads that
     occurred during the review cycle.
1. **What Went Well**:
   - Identify effective problem-solving strategies, rapid pivots, successful
     debugging workflows, and high-value artifacts created.

______________________________________________________________________

### Phase 2: Friction Points & Root-Cause Analysis

1. **What Could Have Been Improved**:
   - Review miscommunications, review pushback, design misunderstandings,
     premature actions (e.g., committing incomplete code), build or test
     failures, coverage regressions, environment mismatches, or command stalls.
1. **Analyze Review Comment Discussions**:
   - For any reviewer critiques, course corrections, or misunderstandings
     surfaced in PR review comments, evaluate what led to the divergence and how
     future sessions can align faster.
1. **Root-Cause & Prevention**:
   - For every major friction point, identify the root cause and formulate a
     concrete rule, skill update, or workflow adjustment to prevent recurrence.

______________________________________________________________________

### Phase 3: Installed Skills Audit & Improvements

Audit all skills utilized, considered, or active during the session (including
built-in skills, plugin skills, shared/system skills, and user-defined skills):

1. **Evaluate Skill Performance**:
   - Were skill instructions clear, complete, and practical?
   - Did any skill mandate unnecessary ceremony, produce bloated output, or miss
     platform-specific edge cases (e.g., non-root userspace, sandboxed
     terminals, `bare` / `subdir` worktree layouts, or alternative VCS)?
1. **Differentiate Skill Mutability**:
   - **Local / User-Owned Skills** (`~/.gemini/config/skills/`,
     `~/.claude/skills/`, `.agents/skills/`, `.claude/skills/`, or a locally
     checked-out plugin repository): Can be updated directly once approved. In a
     `glen`-initialized repository, always make skill edits inside an isolated
     feature worktree (`<root>/<branch-name>/` in `bare`, or
     `<repo>/.worktrees/<branch-name>/` in `subdir`), never directly on the
     default branch.
   - **Third-Party / Read-Only Skills** (built-in skills, external/system
     plugins, read-only mounts): Are read-only and **NOT directly updateable**.
1. **Action for Third-Party / Non-Updateable Skills**:
   - When friction points, subagent prompt gaps, or execution constraints are
     identified in third-party skills, **DO NOT** simply defer to hypothetical
     upstream bug reports or suggestions.
   - Formulate concrete, actionable operational rules, prompt constraints, or
     workarounds and include them in the Phase 4 proposal for the appropriate
     durable destination (personal agent memory when available, global agent
     instructions, or repository instructions) so future sessions apply the
     workaround automatically.

______________________________________________________________________

### Phase 4: Proposal, Budget Check & Durable Persistence

Before modifying any files, check whether anything durable warrants persistence,
keep instruction files lean, route updates by scope, and get explicit user
approval.

| Knowledge Type                     | Target Destination                                                                                                                                       | When to Update                                                                                          |
| :--------------------------------- | :------------------------------------------------------------------------------------------------------------------------------------------------------- | :------------------------------------------------------------------------------------------------------ |
| **Personal Habits & Local Quirks** | Active agent's persistent memory store (when available); otherwise global instructions (`~/.gemini/GEMINI.md`, `~/.claude/CLAUDE.md`)                    | Private preferences, local tooling quirks, personal commit/review habits.                               |
| **Third-Party Skill Workarounds**  | Persistent memory store or global instructions (personal) / repo instructions (team-wide)                                                                | Friction, prompt gaps, or constraints in read-only or external skills.                                  |
| **Private Project Context**        | Persistent project memory (when available)                                                                                                               | Local workspace paths, credential locations, non-shared runtime notes, ephemeral handoff context.       |
| **Team-Shared Repo Conventions**   | `<worktree-path>/AGENTS.md` (or `CLAUDE.md` / `GEMINI.md` per repo convention)                                                                           | Durable architecture invariants, coding conventions, and build/test rules shared with all contributors. |
| **Reusable Workflows**             | Plugin `skills/<name>/SKILL.md`, user skills (`~/.gemini/config/skills/`, `~/.claude/skills/`), or project skills (`.agents/skills/`, `.claude/skills/`) | Multi-step runbooks, tool chains, or procedures that belong behind on-demand loading.                   |

1. **Check the Signal Bar (No-Op Exit)**:
   - If the session was routine and did not surface any reusable lessons,
     instruction/skill fixes, or durable project facts, explain this briefly to
     the user and skip directly to Phase 5 without proposing file edits.
1. **Respect Context Budgets & Avoid Duplication**:
   - **Prefer updating over adding**: Update, condense, or replace superseded
     entries in an existing rule, skill, or memory file rather than creating a
     parallel file or appending endlessly.
   - **Guard always-on prompt budgets**: Always-on instruction files
     (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, or pinned personal memory) are
     loaded on every turn and may be truncated or demoted when oversized. If an
     addition would bloat an always-on file, condense existing text or extract
     multi-step procedures and tool runbooks into an on-demand **skill**
     (`SKILL.md`) or scoped rule instead.
   - **Follow host conventions**: Check the active agent's customization
     conventions (directory layout, frontmatter schema, and documented size
     limits) before creating new rules or skills.
   - **Pick one canonical home**: Never duplicate the same personal preference
     in both a persistent memory store and a global instruction file
     (`~/.gemini/GEMINI.md` / `~/.claude/CLAUDE.md`).
1. **Propose Changes & Wait for Approval**:
   - **Do NOT modify configuration files, repository instructions, skills, or
     commit changes before user approval.**
   - Present a concise proposal outlining each target destination, the
     classification (personal memory vs. shared rule vs. skill), the rationale,
     and the exact planned additions or diffs.
   - When the host supports reviewable proposal artifacts, write the proposal as
     an artifact requesting user feedback; otherwise present a concise diff
     summary directly in chat.
1. **Execute Approved Updates**:
   - Apply only the approved modifications to memory, global instructions,
     repository files, or local skills.
   - In a `glen`-initialized repository (`bare` or `subdir`), tracked files on
     the default branch must **never** be edited directly; use an isolated
     feature worktree (`glen create <branch-name>`).
   - Format modified Markdown files cleanly with `mdformat` if available.
   - If approved changes modify tracked repository files, commit and ship them
     using the **`commit`** (`../commit/SKILL.md`) or **`shipit`**
     (`../shipit/SKILL.md`) skill.

______________________________________________________________________

### Phase 5: Roadmap & Next Session Handoff

1. **Define Actionable Next Steps**:
   - List concrete follow-up tasks and open decisions queued for the next
     session.
1. **Store Handoff State in the Right Place**:
   - Record actionable follow-up work in the project's **issue tracker** (e.g.,
     GitHub Issues) and/or **private project memory** (when available) so the
     next session's `/prime` pairs live Git/PR state with tracked work items.
   - **Do NOT** write transient session roadmaps or task checklists into tracked
     repository instruction files (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`); keep
     those strictly for durable project instructions.
1. **Verify Repository State**:
   - Confirm `git -C <worktree-path> status` (or `jj status`) is clean before
     concluding the retrospective.
