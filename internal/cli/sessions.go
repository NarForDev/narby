package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/transcript"
)

func searchCommand(version string) *cobra.Command {
	var repo, task int64
	var provider, since string
	var limit int
	return command{
		use: "search <text>", short: "Search stored conversations for text",
		args:    cobra.ExactArgs(1),
		timeout: quickTimeout, method: "search", result: func() any { return &[]store.SearchHit{} },
		flags: func(cmd *cobra.Command) {
			cmd.Long = "Find the text, ignoring case, in prompts, messages, commands and their output\n" +
				"of every task's conversation. Newest matches first; the text needs at least\n" +
				"three characters."
			cmd.Flags().Int64Var(&repo, "repo", 0, "Only this repository's tasks")
			cmd.Flags().Int64Var(&task, "task", 0, "Only this task")
			cmd.Flags().StringVar(&provider, "provider", "", "Only conversations with this provider, such as codex")
			cmd.Flags().StringVar(&since, "since", "", "Only events since a date (2026-10-01) or a time ago (36h, 7d)")
			cmd.Flags().IntVar(&limit, "limit", 50, "Show at most this many matches (at most 500)")
		},
		params: func(args []string) (any, error) {
			from, err := parseSince(since, time.Now())
			if err != nil {
				return nil, err
			}
			return map[string]any{"text": args[0], "project": repo, "task": task, "provider": provider, "since": from, "limit": limit}, nil
		},
		print: func(w io.Writer, r any) error {
			hits := *r.(*[]store.SearchHit)
			if len(hits) == 0 {
				_, err := fmt.Fprintln(w, "No matches.")
				return err
			}
			for _, h := range hits {
				fmt.Fprintf(w, "task %d · %s · %s · %s\n", h.TaskID, transcript.Clean(h.TaskTitle), h.At.Local().Format("2006-01-02 15:04"), h.Type)
				snippet := strings.Join(strings.Fields(transcript.Clean(h.Snippet)), " ")
				if _, err := fmt.Fprintf(w, "  %s\n", snippet); err != nil {
					return err
				}
			}
			if len(hits) == limit {
				_, err := fmt.Fprintf(w, "Showing the newest %d matches; narrow the search or raise --limit.\n", limit)
				return err
			}
			return nil
		},
	}.build(version)
}

// parseSince reads a date (2006-01-02, local time) or a duration before now,
// which may be in days (7d). Empty means no limit.
func parseSince(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, time.Local); err == nil {
		return t, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n >= 0 {
			return now.AddDate(0, 0, -n), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("invalid --since %q: use a date such as 2026-10-01 or a time ago such as 36h or 7d", s)
}
