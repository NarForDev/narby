package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func commentCommand(version string) *cobra.Command {
	comment := &cobra.Command{
		Use:   "comment",
		Short: "Comment on lines of a task's files and send the comments to its agent",
		Long: "A comment quotes the lines it is about from a revision: the worktree as it is now,\n" +
			"the task's base commit (--rev base, for removed lines), or any commit. It shows as\n" +
			"outdated once the worktree's lines differ. `send` gives the agent every unsent\n" +
			"comment, with its file, lines and revision, in one message.",
		Args: cobra.NoArgs,
	}
	var file, lines, rev string
	var add *cobra.Command // to read its standard input
	var pending bool
	comment.AddCommand(
		command{
			use: "add <task-id> <text>...", short: "Comment on lines of a file (text - reads standard input)", args: cobra.MinimumNArgs(2),
			timeout: gitTimeout, method: "comment.add", result: func() any { return &supervisor.CommentView{} },
			flags: func(cmd *cobra.Command) {
				add = cmd
				cmd.Flags().StringVar(&file, "file", "", "The `path` of the file, relative to the worktree, as narby diff shows it")
				cmd.Flags().StringVar(&lines, "line", "", "The line, or lines as `start-end`, counted from 1")
				cmd.Flags().StringVar(&rev, "rev", "", "Where the lines are from: a commit, or base (default: the worktree)")
				cmd.MarkFlagRequired("file")
				cmd.MarkFlagRequired("line")
			},
			params: func(args []string) (any, error) {
				task, err := parseID("task", args[0])
				if err != nil {
					return nil, err
				}
				start, end, err := parseLines(lines)
				if err != nil {
					return nil, err
				}
				body := strings.Join(args[1:], " ")
				if body == "-" {
					data, err := io.ReadAll(io.LimitReader(add.InOrStdin(), 1<<20))
					if err != nil {
						return nil, err
					}
					body = string(data)
				}
				return map[string]any{"task": task, "path": file, "line_start": start, "line_end": end, "rev": rev, "body": body}, nil
			},
			print: func(w io.Writer, r any) error {
				c := r.(*supervisor.CommentView)
				_, err := fmt.Fprintf(w, "Added comment %d on %s %s, %s%s\n", c.ID, transcript.Clean(c.Path), commentLines(c.Comment), revision(c.Comment), outdated(*c))
				return err
			},
		}.build(version),
		command{
			use: "list <task-id>", short: "List a task's comments, marking those whose lines have changed", args: cobra.ExactArgs(1),
			timeout: gitTimeout, method: "comment.list", result: func() any { return &[]supervisor.CommentView{} },
			flags: func(cmd *cobra.Command) {
				cmd.Flags().BoolVar(&pending, "pending", false, "Only comments not yet sent")
			},
			params: func(args []string) (any, error) {
				task, err := parseID("task", args[0])
				return map[string]any{"task": task, "pending": pending}, err
			},
			print: printComments,
		}.build(version),
		command{
			use: "remove <comment-id>", short: "Delete a comment", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "comment.remove", result: func() any { return &store.Comment{} }, params: idParams("comment"),
			print: printLine("Removed comment %d", func(r any) []any { return []any{r.(*store.Comment).ID} }),
		}.build(version),
		command{
			use: "send <task-id> [comment-id...]", short: "Send unsent comments (all, or those given) to the task's agent as one message",
			args:    cobra.MinimumNArgs(1),
			timeout: gitTimeout, method: "comment.send", result: func() any { return &supervisor.CommentsSent{} },
			params: func(args []string) (any, error) {
				task, err := parseID("task", args[0])
				if err != nil {
					return nil, err
				}
				ids := []int64{}
				for _, arg := range args[1:] {
					id, err := parseID("comment", arg)
					if err != nil {
						return nil, err
					}
					ids = append(ids, id)
				}
				return map[string]any{"task": task, "ids": ids}, nil
			},
			print: func(w io.Writer, r any) error {
				s := r.(*supervisor.CommentsSent)
				n := plural(len(s.Sent), "comment")
				if s.Queued != nil {
					_, err := fmt.Fprintf(w, "Queued %s as message %d; it starts when the running turn completes.\n", n, s.Queued.ID)
					return err
				}
				_, err := fmt.Fprintf(w, "Sent %s to the agent in turn %d. Follow it with `narby chat <task-id>`.\n", n, s.TurnID)
				return err
			},
		}.build(version),
	)
	return comment
}

// parseLines reads "N" or "N-M".
func parseLines(s string) (start, end int, err error) {
	first, last, isRange := strings.Cut(s, "-")
	start, err = strconv.Atoi(first)
	end = start
	if err == nil && isRange {
		end, err = strconv.Atoi(last)
	}
	if err != nil || start < 1 || end < start {
		return 0, 0, usage(fmt.Errorf("--line is a line number or start-end, counted from 1, not %q", s))
	}
	return start, end, nil
}

func commentLines(c store.Comment) string {
	if c.End > c.Start {
		return fmt.Sprintf("lines %d-%d", c.Start, c.End)
	}
	return fmt.Sprintf("line %d", c.Start)
}

func revision(c store.Comment) string {
	if c.Worktree {
		return "worktree on " + short(c.Commit)
	}
	return "commit " + short(c.Commit)
}

func outdated(c supervisor.CommentView) string {
	if !c.Outdated {
		return ""
	}
	return " (outdated: " + c.Reason + ")"
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func printComments(w io.Writer, r any) error {
	comments := *r.(*[]supervisor.CommentView)
	if len(comments) == 0 {
		_, err := fmt.Fprintln(w, "No comments. Add one with `narby comment add <task-id> --file <path> --line <n> <text>`.")
		return err
	}
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(t, "ID\tFILE\tLINES\tREVISION\tSTATE\tCOMMENT")
	for _, c := range comments {
		state := "unsent"
		if c.SentAt != nil {
			state = "sent"
		}
		if c.Outdated {
			state += ", outdated"
		}
		body, _, _ := strings.Cut(strings.TrimSpace(transcript.Clean(c.Body)), "\n")
		if len(body) > 60 {
			body = body[:57] + "…"
		}
		span := strconv.Itoa(c.Start)
		if c.End > c.Start {
			span += "-" + strconv.Itoa(c.End)
		}
		fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s\t%s\n", c.ID, transcript.Clean(c.Path), span, revision(c.Comment), state, body)
	}
	return t.Flush()
}
