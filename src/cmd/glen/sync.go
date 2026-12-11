package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"git-glen/internal/forksync"
)

func runSync(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("glen sync", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var changeDirFlag string
	var dryRun, jsonOutput bool
	fs.StringVar(&changeDirFlag, "C", "", "Change directory before resolving workspace")
	fs.BoolVar(&dryRun, "dry-run", false, "Preview sync and cleanup actions without modifying local or remote state")
	fs.BoolVar(&jsonOutput, "json", false, "Output sync report in JSON format")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: glen sync [options]\n\n")
		fmt.Fprintf(stderr, "Synchronizes the repository with GitHub after pull requests merge:\n")
		fmt.Fprintf(stderr, "  - Fast-forwards the local default branch (from upstream in fork repos, or origin)\n")
		fmt.Fprintf(stderr, "  - Syncs the fork's default branch via `gh repo sync` (when an upstream remote exists)\n")
		fmt.Fprintf(stderr, "  - Deletes merged remote branches whose tips still match the merged PR head SHA\n")
		fmt.Fprintf(stderr, "  - Removes clean local worktrees and branches with no commits beyond the merged PR head\n\n")
		fmt.Fprintf(stderr, "Options:\n")
		fs.PrintDefaults()
	}

	positionals, err := parseFlagsAndArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(positionals) > 0 {
		fmt.Fprintf(stderr, "Error: unexpected arguments: %s (use -C <dir> to target a repository)\n", strings.Join(positionals, " "))
		return 2
	}

	report, err := forksync.SyncRepo(ctx, forksync.Options{
		Dir:    changeDirFlag,
		DryRun: dryRun,
	})
	if err != nil {
		fmt.Fprintf(stderr, "[ERROR] %v\n", err)
		return 1
	}

	if jsonOutput {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "[ERROR] Failed to format JSON: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, string(data))
		if report.HasErrors() {
			return 1
		}
		return 0
	}

	printSyncReport(stdout, report)
	if report.HasErrors() {
		return 1
	}
	return 0
}

func printSyncReport(w io.Writer, r *forksync.Report) {
	name := filepath.Base(r.RepoDir)
	title := fmt.Sprintf("=== Glen Sync: %s (%s) ===", name, r.Mode)
	if r.DryRun {
		title = fmt.Sprintf("=== Glen Sync (dry-run): %s (%s) ===", name, r.Mode)
	}
	fmt.Fprintln(w, title)
	fmt.Fprintf(w, "Repository:    %s\n", r.RepoDir)
	fmt.Fprintf(w, "Origin:        %s\n", r.Origin)
	if r.Upstream != "" {
		fmt.Fprintf(w, "Upstream:      %s\n", r.Upstream)
	}
	fmt.Fprintf(w, "Default:       %s\n\n", r.DefaultBranch)

	fmt.Fprintf(w, "Local %-8s %s\n", r.DefaultBranch+":", formatRefStatus(r.LocalMain))
	if r.ForkMain != nil {
		fmt.Fprintf(w, "Fork %-9s %s\n", r.DefaultBranch+":", formatRefStatus(*r.ForkMain))
	}

	if len(r.Branches) == 0 {
		fmt.Fprintf(w, "\nBranches:      none (default branch only)\n")
	} else {
		var cleaned, partial, kept, errored []forksync.BranchReport
		for _, br := range r.Branches {
			switch br.Outcome {
			case forksync.OutcomeCleaned, forksync.OutcomeWouldClean:
				cleaned = append(cleaned, br)
			case forksync.OutcomePartial, forksync.OutcomeWouldPartial:
				partial = append(partial, br)
			case forksync.OutcomeError:
				errored = append(errored, br)
			default:
				kept = append(kept, br)
			}
		}

		cleanHeading := "Cleaned"
		partialHeading := "Partial (local kept)"
		if r.DryRun {
			cleanHeading = "Would clean"
			partialHeading = "Would clean remote only (local kept)"
		}
		width := 24
		for _, br := range r.Branches {
			if len(br.Branch) > width {
				width = len(br.Branch)
			}
		}
		printBranchSection(w, cleanHeading, cleaned, width)
		printBranchSection(w, partialHeading, partial, width)
		printBranchSection(w, "Kept", kept, width)
		printBranchSection(w, "Branch errors", errored, width)
	}

	if len(r.Warnings) > 0 {
		fmt.Fprintf(w, "\nWarnings (%d):\n", len(r.Warnings))
		for _, warn := range r.Warnings {
			fmt.Fprintf(w, "  - %s\n", warn)
		}
	}
	if len(r.Errors) > 0 {
		fmt.Fprintf(w, "\nErrors (%d):\n", len(r.Errors))
		for _, e := range r.Errors {
			fmt.Fprintf(w, "  - %s\n", e)
		}
	}
}

func formatRefStatus(s forksync.RefSyncStatus) string {
	var label string
	switch s.Status {
	case "up_to_date":
		label = "up to date"
	case "fast_forwarded":
		label = "fast-forwarded"
	case "would_fast_forward":
		label = "would fast-forward"
	case "would_sync":
		label = "would sync"
	default:
		label = strings.ReplaceAll(s.Status, "_", " ")
	}
	if s.Detail != "" {
		return fmt.Sprintf("%s (%s)", label, s.Detail)
	}
	return label
}

func printBranchSection(w io.Writer, heading string, items []forksync.BranchReport, width int) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s (%d):\n", heading, len(items))
	for _, br := range items {
		fmt.Fprintf(w, "  %-*s  %s\n", width, br.Branch, br.Reason)
	}
}
