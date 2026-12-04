package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func diffCommand(version string) *cobra.Command {
	var stat, worktree bool
	var commit, commits string
	// scope says what was compared, to follow "changes" or "changed".
	scope := func(d *supervisor.TaskDiff) string {
		switch {
		case commit != "":
			return "in commit " + short(d.To)
		case commits != "":
			return fmt.Sprintf("from %s to %s", short(d.From), short(d.To))
		case worktree:
			return fmt.Sprintf("uncommitted on %s since %s", d.Branch, short(d.From))
		}
		return fmt.Sprintf("on %s since %s", d.Branch, short(d.Base))
	}
	return command{
		use: "diff <task-id>", short: "Show what changed in a task's worktree since it started", args: cobra.ExactArgs(1),
		timeout: quickTimeout, method: "task.diff", result: func() any { return &supervisor.TaskDiff{} },
		flags: func(cmd *cobra.Command) {
			cmd.Flags().BoolVar(&stat, "stat", false, "List changed files and line counts only")
			cmd.Flags().StringVar(&commit, "commit", "", "Show only the changes one commit made")
			cmd.Flags().StringVar(&commits, "range", "", "Show the changes between two commits, as `from..to`")
			cmd.Flags().BoolVar(&worktree, "worktree", false, "Show only uncommitted changes")
			cmd.MarkFlagsMutuallyExclusive("commit", "range", "worktree")
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]any{"id": id, "stat": stat, "commit": commit, "range": commits, "worktree": worktree}, err
		},
		print: func(w io.Writer, r any) error {
			d := r.(*supervisor.TaskDiff)
			if len(d.Files) == 0 {
				_, err := fmt.Fprintf(w, "No changes %s.\n", scope(d))
				return err
			}
			if stat {
				return printStat(w, d, scope(d))
			}
			return printPatch(w, d.Patch, d.Truncated, isTerminal(w) || wantsColor(w))
		},
	}.build(version)
}

func short(commit string) string {
	return commit[:min(len(commit), 12)]
}

func printStat(w io.Writer, d *supervisor.TaskDiff, scope string) error {
	t := tabwriter.NewWriter(w, 0, 4, 1, ' ', 0)
	var added, deleted int
	for _, f := range d.Files {
		counts := fmt.Sprintf("+%d -%d", f.Added, f.Deleted)
		if f.Binary {
			counts = "binary"
		}
		fmt.Fprintf(t, " %s\t| %s\n", transcript.Clean(f.Path), counts)
		added, deleted = added+f.Added, deleted+f.Deleted
	}
	if err := t.Flush(); err != nil {
		return err
	}
	files := "files"
	if len(d.Files) == 1 {
		files = "file"
	}
	_, err := fmt.Fprintf(w, "%d %s changed, +%d -%d %s\n", len(d.Files), files, added, deleted, scope)
	return err
}

// printPatch writes the patch with terminal control removed, colored in a
// terminal. Lines are colored by where they are, not only how they start, so
// file content such as "++ b/x" (shown as "+++ b/x") is never styled as a
// file header.
func printPatch(w io.Writer, patch string, truncated, color bool) error {
	var b strings.Builder
	inHunk := false
	for _, line := range strings.SplitAfter(transcript.Clean(patch), "\n") {
		if line == "" {
			continue
		}
		code := ""
		switch {
		case strings.HasPrefix(line, "diff --git "): // hunk lines never start with "d"
			inHunk, code = false, "1"
		case strings.HasPrefix(line, "@@"): // nor with "@"
			inHunk, code = true, "36"
		case !inHunk:
			code = "1"
		case strings.HasPrefix(line, "+"):
			code = "32"
		case strings.HasPrefix(line, "-"):
			code = "31"
		}
		if !color {
			code = ""
		}
		if code == "" {
			b.WriteString(line)
			continue
		}
		text, newline := strings.CutSuffix(line, "\n")
		b.WriteString("\x1b[" + code + "m" + text + "\x1b[0m")
		if newline {
			b.WriteString("\n")
		}
	}
	if truncated {
		b.WriteString("\n… the diff is too large to show in full; use --stat for every file.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}
