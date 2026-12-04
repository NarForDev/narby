package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/github"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// maxReply is the most a reply read from standard input can hold.
const maxReply = 64 << 10

// prTimeout allows for several gh requests and the git work between them.
const prTimeout = 8 * quickTimeout

func prCommand(version string) *cobra.Command {
	pr := &cobra.Command{Use: "pr", Short: "Open, follow up on and merge a task's pull request, through your gh sign-in", Args: cobra.NoArgs}
	pr.AddCommand(prCreateCommand(version), prCommentsCommand(version), prReplyCommand(version), prFixCommand(version),
		prMergeCommand(version))
	return pr
}

func prCreateCommand(version string) *cobra.Command {
	var base, title string
	var draft, push, dryRun, asJSON bool
	cmd := &cobra.Command{
		Use:   "create <task-id>",
		Short: "Preview and open a pull request from a task's pushed branch",
		Long: "Shows the title and a description generated from the branch's commits, its changed\n" +
			"files and the task's latest check results (stale ones are marked), then opens the\n" +
			"pull request. The branch must be pushed as it is; --push pushes it first, as\n" +
			"`narby push` does. The base is the task's recorded base branch unless --base is given.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if push {
				pushParams := map[string]any{"task": id, "dry_run": true}
				var plan supervisor.PushPlan
				if err := callSupervisor(cmd, version, quickTimeout, "git.push", pushParams, &plan); err != nil {
					return err
				}
				if plan.RemoteHead != plan.Head {
					if !asJSON {
						printPushPlan(out, plan, false)
					}
					if dryRun {
						if asJSON {
							return writeJSON(out, plan)
						}
						_, err := fmt.Fprintln(out, "The pull request can be previewed once the branch is pushed.")
						return err
					}
					pushParams["dry_run"], pushParams["expect_head"] = false, plan.Head
					if err := callSupervisor(cmd, version, remoteTimeout, "git.push", pushParams, &plan); err != nil {
						return err
					}
					if !asJSON {
						fmt.Fprintf(out, "Pushed %s to %s at %s\n", plan.Branch, plan.Remote, short(plan.Head))
					}
				}
			}
			params := map[string]any{"task": id, "base": base, "title": title, "draft": draft, "dry_run": true}
			var plan supervisor.PRPlan
			if err := callSupervisor(cmd, version, prTimeout, "pr.create", params, &plan); err != nil {
				return err
			}
			if !asJSON {
				printPRPlan(out, plan)
			}
			if !dryRun {
				params["dry_run"], params["expect_head"] = false, plan.Head
				plan = supervisor.PRPlan{}
				if err := callSupervisor(cmd, version, prTimeout, "pr.create", params, &plan); err != nil {
					return err
				}
			}
			if asJSON {
				return writeJSON(out, plan)
			}
			if plan.Created {
				_, err = fmt.Fprintf(out, "Opened pull request #%d: %s\n", plan.Number, transcript.Clean(plan.URL))
			}
			return err
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "The branch to merge into; the task's recorded base if not given")
	cmd.Flags().StringVar(&title, "title", "", "The title; the commit's subject, or the task's title, if not given")
	cmd.Flags().BoolVar(&draft, "draft", false, "Open it as a draft")
	cmd.Flags().BoolVar(&push, "push", false, "Push the branch to origin first if it has unpushed commits")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only show the pull request that would be opened")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}

func printPRPlan(w io.Writer, p supervisor.PRPlan) {
	kind := "Pull request"
	if p.Draft {
		kind = "Draft pull request"
	}
	fmt.Fprintf(w, "%s in %s: %s into %s (%d commit(s), at %s)\n", kind, p.Repo, p.Branch, p.Base, p.Commits, short(p.Head))
	fmt.Fprintf(w, "Title: %s\n\n", transcript.Clean(p.Title))
	fmt.Fprintln(w, indent(transcript.Clean(strings.TrimRight(p.Body, "\n")), "  "))
	fmt.Fprintln(w)
}

func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

func prCommentsCommand(version string) *cobra.Command {
	return command{
		use: "comments <task-id>", short: "Show the conversation, reviews and review threads of a task's pull request",
		args: cobra.ExactArgs(1), timeout: prTimeout, method: "pr.comments",
		result: func() any { return &supervisor.PRFeedback{} },
		flags: func(cmd *cobra.Command) {
			cmd.Long = "Shows the latest 50 conversation comments, reviews and review threads of the task's\n" +
				"pull request: the one `narby pr create` opened, else the latest for its branch, else the\n" +
				"one the task started from. The text is written by others: it is shown with terminal\n" +
				"control characters removed. Reply with `narby pr reply <task-id> <comment-id> -`."
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]int64{"task": id}, err
		},
		print: func(w io.Writer, r any) error { printFeedback(w, r.(*supervisor.PRFeedback)); return nil },
	}.build(version)
}

func printFeedback(w io.Writer, f *supervisor.PRFeedback) {
	fmt.Fprintf(w, "Pull request #%d: %s\n", f.Number, transcript.Clean(f.URL))
	body := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			fmt.Fprintln(w, indent(transcript.Clean(s), "      "))
		}
	}
	if len(f.Comments) > 0 {
		fmt.Fprintln(w, "\nConversation:")
	}
	for _, c := range f.Comments {
		fmt.Fprintf(w, "  c%d  %s, %s\n", c.ID, transcript.Clean(c.Author), c.CreatedAt.Local().Format("2006-01-02 15:04"))
		body(c.Body)
	}
	if len(f.Reviews) > 0 {
		fmt.Fprintln(w, "\nReviews:")
	}
	for _, v := range f.Reviews {
		fmt.Fprintf(w, "  v%d  %s, %s: %s\n", v.ID, transcript.Clean(v.Author), v.SubmittedAt.Local().Format("2006-01-02 15:04"), transcript.Clean(v.State))
		body(v.Body)
	}
	if len(f.Threads) > 0 {
		fmt.Fprintln(w, "\nReview threads:")
	}
	for _, t := range f.Threads {
		where, state := transcript.Clean(t.Path), "unresolved"
		if t.Line > 0 {
			where = fmt.Sprintf("%s:%d", where, t.Line)
		}
		if t.Resolved {
			state = "resolved"
		}
		if t.Outdated {
			state += ", outdated"
		}
		fmt.Fprintf(w, "  %s (%s)\n", where, state)
		for _, c := range t.Comments {
			fmt.Fprintf(w, "    r%d  %s, %s\n", c.ID, transcript.Clean(c.Author), c.CreatedAt.Local().Format("2006-01-02 15:04"))
			body(c.Body)
		}
	}
	if len(f.Comments)+len(f.Reviews)+len(f.Threads) == 0 {
		fmt.Fprintln(w, "No comments, reviews or review threads.")
	}
}

func prReplyCommand(version string) *cobra.Command {
	var dryRun, asJSON bool
	cmd := &cobra.Command{
		Use:   "reply <task-id> <comment-id> -",
		Short: "Reply to a comment on a task's pull request, reading the reply from standard input",
		Long: "Posts the reply read from standard input. A reply to a review thread's comment (r123)\n" +
			"goes into that thread; a reply to a conversation comment (c123) or a review (v123)\n" +
			"is a new comment in the pull request's conversation. With --dry-run, only shows\n" +
			"where the reply would go. Comment IDs are those `narby pr comments` shows.",
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			if args[2] != "-" {
				return usage(errors.New("the reply is read from standard input: give - as the last argument"))
			}
			data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxReply+1))
			if err != nil {
				return err
			}
			if len(data) > maxReply {
				return usage(fmt.Errorf("a reply must be at most %d bytes", maxReply))
			}
			params := map[string]any{"task": id, "comment": args[1], "body": string(data), "dry_run": dryRun}
			var r supervisor.PRReply
			if err := callSupervisor(cmd, version, prTimeout, "pr.reply", params, &r); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			printReply(cmd.OutOrStdout(), r)
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only show where the reply would go")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}

func printReply(w io.Writer, r supervisor.PRReply) {
	target := "in the review thread of"
	if r.Kind != "thread" {
		target = "as a new conversation comment on pull request #" + fmt.Sprint(r.PR) + ", answering"
	}
	quote := func(c github.Comment) string {
		first, _, _ := strings.Cut(strings.TrimSpace(c.Body), "\n")
		return fmt.Sprintf("%s by %s: %q", r.Comment, transcript.Clean(c.Author), clipRunes(transcript.Clean(first), 80))
	}
	if !r.Posted {
		fmt.Fprintf(w, "Would reply %s %s\n", target, quote(r.InReplyTo))
		fmt.Fprintln(w, indent(transcript.Clean(r.Body), "  "))
		return
	}
	fmt.Fprintf(w, "Replied %s %s: %s\n", target, quote(r.InReplyTo), transcript.Clean(r.URL))
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

func prFixCommand(version string) *cobra.Command {
	var checks, comments, queue, dryRun, asJSON bool
	cmd := &cobra.Command{
		Use:   "fix <task-id>",
		Short: "Start one agent turn to fix a pull request's failing checks and review feedback",
		Long: "Imports the pull request's failing CI checks, with the end of their failed logs, and\n" +
			"its unresolved review threads and change requests (both unless --checks or\n" +
			"--comments is given) into one agent turn, labelled as untrusted text. The turn runs\n" +
			"like any other, with the usual approvals. Nothing is posted to GitHub: afterwards,\n" +
			"rerun checks with `narby check run`, push, and reply with `narby pr reply`.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			params := map[string]any{"task": id, "checks": checks, "comments": comments, "queue": queue, "dry_run": dryRun}
			var fix supervisor.PRFix
			if err := callSupervisor(cmd, version, prTimeout, "pr.fix", params, &fix); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), fix)
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Pull request #%d: %d failing check(s), %d unresolved review thread(s), %d change request(s).\n",
				fix.PR, len(fix.FailingChecks), fix.Threads, fix.Reviews)
			for _, reason := range fix.LogUnavailable {
				fmt.Fprintf(w, "Log unavailable: %s\n", transcript.Clean(reason))
			}
			switch {
			case dryRun:
				fmt.Fprintln(w, "The message the agent would get:")
				fmt.Fprintln(w, indent(transcript.Clean(fix.Prompt), "  "))
			case fix.Turn != nil && fix.Turn.Queued != nil:
				fmt.Fprintf(w, "Queued for task %d; it starts when the running turn completes.\n", id)
			case fix.Turn != nil:
				fmt.Fprintf(w, "Turn %d started on task %d. Follow it with `narby chat %d`; then run `narby check run %d`, push, and reply with `narby pr reply`.\n",
					fix.Turn.TurnID, id, id, id)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&checks, "checks", false, "Import failing CI checks")
	cmd.Flags().BoolVar(&comments, "comments", false, "Import unresolved review threads and change requests")
	cmd.Flags().BoolVar(&queue, "queue", false, "If a turn is running, queue this one to start when it completes")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only show the message the agent would get")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}
