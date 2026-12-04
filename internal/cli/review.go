package cli

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func reviewCommand(version string) *cobra.Command {
	review := &cobra.Command{
		Use:   "review",
		Short: "Track which of a task's changed files you have reviewed, and have an agent review them",
		Long: "Marking a file records its current content. If the file changes afterwards, by the\n" +
			"agent or anyone else, it shows as changed until you mark it again. `review agent`\n" +
			"has the task's provider review the changes read-only.",
		Args: cobra.NoArgs,
	}
	review.AddCommand(
		command{
			use: "mark <task-id> <path>...", short: "Mark changed files reviewed as they are now", args: cobra.MinimumNArgs(2),
			timeout: quickTimeout, method: "review.mark", result: func() any { return &supervisor.ReviewStatus{} },
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"task": id, "paths": args[1:]}, err
			},
			print: printReview,
		}.build(version),
		command{
			use: "status <task-id>", short: "Show which changed files are reviewed, changed since review, or unreviewed", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "review.status", result: func() any { return &supervisor.ReviewStatus{} },
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]int64{"task": id}, err
			},
			print: printReview,
		}.build(version),
	)
	review.AddCommand(agentReviewCommands(version)...)
	return review
}

func printReview(w io.Writer, r any) error {
	s := r.(*supervisor.ReviewStatus)
	if len(s.Files) == 0 {
		_, err := fmt.Fprintf(w, "No changes on %s since %s.\n", s.Branch, short(s.Base))
		return err
	}
	marks := map[string]string{"reviewed": "✓", "changed": "!", "unreviewed": "·"}
	labels := map[string]string{"reviewed": "reviewed", "changed": "changed since review", "unreviewed": "unreviewed"}
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	reviewed := 0
	for _, f := range s.Files {
		if f.State == "reviewed" {
			reviewed++
		}
		fmt.Fprintf(t, "%s %s\t%s\n", marks[f.State], transcript.Clean(f.Path), labels[f.State])
	}
	if err := t.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "%d of %d changed files reviewed on %s\n", reviewed, len(s.Files), s.Branch)
	return err
}
