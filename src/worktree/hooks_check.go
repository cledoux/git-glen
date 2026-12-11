package worktree

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const maxHookFileBytes = 256 * 1024

// HookSource identifies where the inspected Git hooks directory originated.
type HookSource string

const (
	HookSourceRepoHooks     HookSource = "repo hooks"
	HookSourceCoreHooksPath HookSource = "core.hooksPath"
	HookSourceTemplateDir   HookSource = "init.templateDir"
	HookSourceTemplateEnv   HookSource = "GIT_TEMPLATE_DIR"
)

// UnsafeHookFinding records one line in an executable hook file that hardcodes
// a worktree-unsafe relative .git/ path.
type UnsafeHookFinding struct {
	File string
	Line int
	Text string
}

// HookCheckReport summarizes findings from a pre-initialization hook check.
type HookCheckReport struct {
	Source           HookSource
	HooksDir         string
	ResolvedDir      string
	Findings         []UnsafeHookFinding
	TemplateSource   HookSource
	TemplateHooksDir string
	TemplateResolved string
	TemplateFindings []UnsafeHookFinding
}

// HasFindings reports whether any worktree-unsafe hook lines were detected.
func (r *HookCheckReport) HasFindings() bool {
	return r != nil && len(r.Findings) > 0
}

// AffectedFiles returns the sorted unique list of hook file paths in Findings.
func (r *HookCheckReport) AffectedFiles() []string {
	if r == nil || len(r.Findings) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(r.Findings))
	var files []string
	for _, f := range r.Findings {
		if _, ok := seen[f.File]; ok {
			continue
		}
		seen[f.File] = struct{}{}
		files = append(files, f.File)
	}
	sort.Strings(files)
	return files
}

// WriteDetails writes the diagnostic breakdown (root cause, inspected hooks
// directory, affected lines, template provenance, and remediation instructions)
// into sb so both library errors and CLI output share one authoritative format.
func (r *HookCheckReport) WriteDetails(sb *strings.Builder) {
	if r == nil {
		return
	}

	sb.WriteString("Why this breaks in linked worktrees:\n")
	sb.WriteString("  Git executes hooks with cwd set to the active worktree root. In a linked\n")
	sb.WriteString("  worktree (every checkout in bare layout, and feature branches in subdir\n")
	sb.WriteString("  layout), .git is a gitdir pointer file rather than a directory, so hardcoded\n")
	sb.WriteString("  relative .git/... paths fail with \"Not a directory\" (ENOTDIR) or fail\n")
	sb.WriteString("  silently when stderr is redirected.\n\n")

	fmt.Fprintf(sb, "Hooks directory: %s (%s)\n", r.HooksDir, r.Source)
	if r.ResolvedDir != "" && r.ResolvedDir != r.HooksDir {
		fmt.Fprintf(sb, "Symlink target:  %s\n", r.ResolvedDir)
	}
	sb.WriteString("Affected hook lines:\n")
	for _, f := range r.Findings {
		fmt.Fprintf(sb, "  %s:%d: %s\n", f.File, f.Line, f.Text)
	}

	if r.TemplateHooksDir != "" && len(r.TemplateFindings) > 0 {
		sb.WriteString("\nTemplate source also affected:\n")
		fmt.Fprintf(sb, "  %s (%s) also contains worktree-unsafe hooks.\n", r.TemplateHooksDir, r.TemplateSource)
		if r.TemplateResolved != "" && r.TemplateResolved != r.TemplateHooksDir {
			fmt.Fprintf(sb, "  Symlink target: %s\n", r.TemplateResolved)
		}
		sb.WriteString("  Update the template hooks as well so future clones/inits do not copy broken hooks:\n")
		seen := make(map[string]struct{}, len(r.TemplateFindings))
		for _, f := range r.TemplateFindings {
			if _, ok := seen[f.File]; ok {
				continue
			}
			seen[f.File] = struct{}{}
			fmt.Fprintf(sb, "    %s\n", f.File)
		}
	}

	sb.WriteString("\nHow to fix (glen does not modify your hooks automatically):\n")
	sb.WriteString("  1. Replace hardcoded .git/hooks/... calls with Git-resolved hook paths:\n")
	sb.WriteString("       hooks_dir=$(git rev-parse --git-path hooks) || exit 0\n")
	sb.WriteString("       \"$hooks_dir/<hook-name>\"\n")
	sb.WriteString("  2. Replace hardcoded .git/<file> reads/writes with Git-resolved directories:\n")
	sb.WriteString("       git_dir=$(git rev-parse --git-dir)           # per-worktree state (e.g. tags)\n")
	sb.WriteString("       common_dir=$(git rev-parse --git-common-dir) # shared across all worktrees\n")
	sb.WriteString("  3. If these hooks came from a template (init.templateDir / GIT_TEMPLATE_DIR),\n")
	sb.WriteString("     fix the template hooks and copy the updated files into this repository.\n")
}

// UnsafeHooksError indicates that initialization or repair was blocked because
// active or template-seeded Git hooks contain worktree-unsafe relative .git/ paths.
type UnsafeHooksError struct {
	Target string
	Layout Layout
	Report *HookCheckReport
}

func (e *UnsafeHooksError) Error() string {
	var sb strings.Builder
	sb.WriteString("refusing to initialize worktree workspace: found worktree-unsafe Git hooks\n\n")
	if e.Report != nil {
		e.Report.WriteDetails(&sb)
	}
	sb.WriteString("\nAfter updating the hooks, re-run initialization, or bypass this check with:\n")
	if e.Target != "" {
		fmt.Fprintf(&sb, "  glen init --allow-unsafe-hooks %s", e.Target)
	} else {
		sb.WriteString("  glen init --allow-unsafe-hooks")
	}
	return sb.String()
}

// CheckInitHooks inspects the Git hooks that will execute for the given
// initialization scenario without mutating the repository.
func CheckInitHooks(ctx context.Context, scen Scenario, resolvedPath string) (*HookCheckReport, error) {
	gitDir, workTree := resolveScenarioGitPaths(ctx, scen, resolvedPath)

	if gitDir != "" {
		if hooksPath := resolveRepoHooksPath(ctx, gitDir, workTree); hooksPath != "" {
			return scanHooksDirReport(HookSourceCoreHooksPath, hooksPath)
		}

		repoHooksDir := filepath.Join(gitDir, "hooks")
		report, err := scanHooksDirReport(HookSourceRepoHooks, repoHooksDir)
		if err != nil || !report.HasFindings() {
			return report, err
		}

		// Also check if the user's configured template directory has unsafe hooks so
		// agents know to fix both the repo copy and the upstream template source.
		if tmplSrc, tmplHooksDir := resolveTemplateHooksDir(ctx); tmplHooksDir != "" && filepath.Clean(tmplHooksDir) != filepath.Clean(repoHooksDir) {
			if tmplReport, tmplErr := scanHooksDirReport(tmplSrc, tmplHooksDir); tmplErr == nil && tmplReport.HasFindings() {
				report.TemplateSource = tmplSrc
				report.TemplateHooksDir = tmplReport.HooksDir
				report.TemplateResolved = tmplReport.ResolvedDir
				report.TemplateFindings = tmplReport.Findings
			}
		}
		return report, nil
	}

	// New repository (greenfield or fresh remote clone): check global/system
	// core.hooksPath first, then GIT_TEMPLATE_DIR / init.templateDir.
	if globalHooksPath := gitConfigGlobalOrSystem(ctx, "core.hooksPath"); globalHooksPath != "" {
		if filepath.IsAbs(globalHooksPath) {
			return scanHooksDirReport(HookSourceCoreHooksPath, globalHooksPath)
		}
		return &HookCheckReport{Source: HookSourceCoreHooksPath, HooksDir: globalHooksPath}, nil
	}

	if tmplSrc, tmplHooksDir := resolveTemplateHooksDir(ctx); tmplHooksDir != "" {
		return scanHooksDirReport(tmplSrc, tmplHooksDir)
	}

	return &HookCheckReport{}, nil
}

// CheckHooksDir inspects all executable non-.sample text files in hooksDir for
// hardcoded relative .git/ paths that fail in linked Git worktrees.
func CheckHooksDir(hooksDir string) ([]UnsafeHookFinding, error) {
	if strings.TrimSpace(hooksDir) == "" {
		return nil, nil
	}
	info, err := os.Stat(hooksDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, nil
	}
	if !info.IsDir() {
		return nil, nil
	}

	entries, err := os.ReadDir(hooksDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read hooks directory %s: %w", hooksDir, err)
	}

	var findings []UnsafeHookFinding
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".sample") {
			continue
		}
		fullPath := filepath.Join(hooksDir, name)
		fileFindings, err := scanHookFile(fullPath)
		if err != nil {
			continue
		}
		findings = append(findings, fileFindings...)
	}
	return findings, nil
}

func scanHooksDirReport(source HookSource, hooksDir string) (*HookCheckReport, error) {
	cleanDir := filepath.Clean(hooksDir)
	resolved := ""
	if realDir, err := filepath.EvalSymlinks(cleanDir); err == nil {
		realDir = filepath.Clean(realDir)
		if realDir != cleanDir {
			resolved = realDir
		}
	}
	findings, err := CheckHooksDir(cleanDir)
	if err != nil {
		return nil, err
	}
	return &HookCheckReport{
		Source:      source,
		HooksDir:    cleanDir,
		ResolvedDir: resolved,
		Findings:    findings,
	}, nil
}

func resolveScenarioGitPaths(ctx context.Context, scen Scenario, resolvedPath string) (gitDir, workTree string) {
	switch scen {
	case ScenarioCloneConvert, ScenarioSubdirInit, ScenarioSubdirRepair:
		return filepath.Join(resolvedPath, ".git"), resolvedPath
	case ScenarioBareRepair:
		bareDir := filepath.Join(resolvedPath, ".bare")
		branch, _ := ProbeDefaultBranch(ctx, bareDir)
		if branch == "" {
			branch = "main"
		}
		mainDir := filepath.Join(resolvedPath, filepath.FromSlash(branch))
		if info, err := os.Stat(mainDir); err == nil && info.IsDir() {
			return bareDir, mainDir
		}
		return bareDir, ""
	case ScenarioLegacyMigrate:
		repoDir := filepath.Join(resolvedPath, "repo")
		return filepath.Join(repoDir, ".git"), repoDir
	case ScenarioRemoteClone:
		if resolvedPath != "" {
			if absTarget, err := filepath.Abs(resolvedPath); err == nil {
				if isBareDirPresent(filepath.Join(absTarget, ".bare")) {
					return resolveScenarioGitPaths(ctx, ScenarioBareRepair, absTarget)
				}
				if info, err := os.Stat(filepath.Join(absTarget, ".git")); err == nil && info.IsDir() {
					return filepath.Join(absTarget, ".git"), absTarget
				}
			}
		}
		return "", ""
	default:
		return "", ""
	}
}

func resolveRepoHooksPath(ctx context.Context, gitDir, workTree string) string {
	ctx, cancel := context.WithTimeout(ctx, gitConfigTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "--git-dir="+gitDir, "config", "--get", "--path", "core.hooksPath")
	cmd.Dir = gitDir
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return ""
	}
	p := strings.TrimSpace(stdout.String())
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) && workTree != "" {
		return filepath.Clean(filepath.Join(workTree, p))
	}
	return filepath.Clean(p)
}

func resolveTemplateHooksDir(ctx context.Context) (HookSource, string) {
	if envDir, ok := os.LookupEnv("GIT_TEMPLATE_DIR"); ok {
		envDir = strings.TrimSpace(envDir)
		if envDir == "" {
			return "", ""
		}
		if abs, err := filepath.Abs(envDir); err == nil {
			envDir = abs
		}
		return HookSourceTemplateEnv, filepath.Join(envDir, "hooks")
	}

	tmplDir := gitConfigGlobalOrSystem(ctx, "init.templateDir")
	if tmplDir == "" {
		return "", ""
	}
	return HookSourceTemplateDir, filepath.Join(tmplDir, "hooks")
}

func gitConfigGlobalOrSystem(ctx context.Context, key string) string {
	for _, scope := range []string{"--global", "--system"} {
		cctx, cancel := context.WithTimeout(ctx, gitConfigTimeout)
		cmd := exec.CommandContext(cctx, "git", "config", scope, "--get", "--path", key)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		err := cmd.Run()
		cancel()
		if err == nil {
			if val := strings.TrimSpace(stdout.String()); val != "" {
				return filepath.Clean(val)
			}
		}
	}
	return ""
}

func scanHookFile(path string) ([]UnsafeHookFinding, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	// Git only executes hooks with an executable bit set.
	if info.Mode()&0o111 == 0 {
		return nil, nil
	}
	if info.Size() == 0 || info.Size() > maxHookFileBytes {
		return nil, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Skip binary executables (compiled hook runners).
	probeLen := len(data)
	if probeLen > 8192 {
		probeLen = 8192
	}
	if bytes.IndexByte(data[:probeLen], 0) >= 0 {
		return nil, nil
	}

	var findings []UnsafeHookFinding
	lines := strings.Split(string(data), "\n")
	for i, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		code := stripScriptComment(line)
		if code == "" {
			continue
		}
		if hasHardcodedDotGitPath(code) {
			findings = append(findings, UnsafeHookFinding{
				File: path,
				Line: i + 1,
				Text: strings.TrimSpace(line),
			})
		}
	}
	return findings, nil
}

// stripScriptComment removes full-line and unquoted inline '#' comments (and
// full-line '//' comments) without stripping '#' inside quotes or parameter
// expansions such as ${var#prefix} or $#.
func stripScriptComment(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
		return ""
	}

	inSingle := false
	inDouble := false
	escaped := false

	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && !inSingle {
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if c == '#' && !inSingle && !inDouble {
			if i == 0 || isCommentIntroBoundary(line[i-1]) {
				return strings.TrimSpace(line[:i])
			}
		}
	}
	return trimmed
}

func isCommentIntroBoundary(b byte) bool {
	switch b {
	case ' ', '\t', ';', '|', '&', '(', ')':
		return true
	default:
		return false
	}
}

// hasHardcodedDotGitPath reports whether code references a relative .git/...
// path (e.g., ".git/hooks/post-merge", "./.git/tags", "-Rf.git/tags.$$",
// "$PWD/.git/HEAD", "$(git rev-parse --show-toplevel)/.git/hooks/foo") while
// ignoring exclude flags (--exclude=.git/), escaped regexes (\.git/),
// glob patterns (*/.git/*), URLs/bare repos (repo.git/info), and absolute
// paths (/path/to/repo/.git/).
func hasHardcodedDotGitPath(code string) bool {
	const needle = ".git/"
	offset := 0
	for {
		rel := strings.Index(code[offset:], needle)
		if rel < 0 {
			return false
		}
		idx := offset + rel
		offset = idx + len(needle)

		if isUnsafeDotGitOccurrence(code, idx) {
			return true
		}
	}
}

func isUnsafeDotGitOccurrence(code string, idx int) bool {
	if idx == 0 {
		return true
	}

	prev := code[idx-1]
	switch {
	case prev == '\\' || prev == '#' || prev == '%':
		// Escaped regex (\.git/) or shell parameter expansion (${var#.git/}).
		return false

	case isPathBoundary(prev):
		if isExcludeFlagValue(code, idx) {
			return false
		}
		return true

	case prev == '/':
		// "./.git/"
		if idx >= 2 && code[idx-2] == '.' && (idx == 2 || isPathBoundary(code[idx-3])) {
			return !isExcludeFlagValue(code, idx-2)
		}
		// "$PWD/.git/" or "${PWD}/.git/"
		if strings.HasSuffix(code[:idx], "$PWD/") || strings.HasSuffix(code[:idx], "${PWD}/") {
			return true
		}
		// "$(pwd)/.git/", "$(git rev-parse --show-toplevel)/.git/", "`pwd`/.git/"
		if idx >= 2 && (code[idx-2] == ')' || code[idx-2] == '`') {
			return true
		}
		return false

	case isASCIILetter(prev):
		// Short option glued directly to .git/, e.g. "ctags -Rf.git/tags.$$" or "-f.git/tags".
		start := idx - 1
		for start > 0 && isASCIILetter(code[start-1]) {
			start--
		}
		if start == 0 || code[start-1] != '-' {
			return false
		}
		dashPos := start - 1
		if dashPos == 0 {
			return true
		}
		// Reject "--flag.git/" and "my-repo.git/".
		if code[dashPos-1] == '-' {
			return false
		}
		return isShortFlagBoundary(code[dashPos-1])

	default:
		return false
	}
}

func isPathBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '"', '\'', '`', '(', '=', '<', '>', ';', ':', '{', ',', '[':
		return true
	default:
		return false
	}
}

func isShortFlagBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '"', '\'', '`', '(', ';', '|', '&':
		return true
	default:
		return false
	}
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// isExcludeFlagValue reports whether the token starting at pathStart is the
// value of an exclusion/ignore CLI flag (e.g. --exclude=.git/, --exclude=".git/",
// --exclude .git/, --exclude-dir=./.git/, --ignore=.git/).
func isExcludeFlagValue(code string, pathStart int) bool {
	i := pathStart
	// Skip optional opening quote immediately before the path.
	if i > 0 && (code[i-1] == '"' || code[i-1] == '\'') {
		i--
	}
	if i == 0 {
		return false
	}

	var flagEnd int
	switch code[i-1] {
	case '=':
		flagEnd = i - 1
	case ' ', '\t':
		j := i - 1
		for j > 0 && (code[j-1] == ' ' || code[j-1] == '\t') {
			j--
		}
		flagEnd = j
	default:
		return false
	}

	start := flagEnd
	for start > 0 && !isShortFlagBoundary(code[start-1]) {
		start--
	}
	flagName := strings.ToLower(code[start:flagEnd])
	if !strings.HasPrefix(flagName, "-") {
		return false
	}
	return strings.Contains(flagName, "exclude") || strings.Contains(flagName, "ignore")
}
