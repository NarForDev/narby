package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// agentReviewCommands are the `review` subcommands for agent reviews.
func agentReviewCommands(version string) []*cobra.Command {
	return []*cobra.Command{
		agentReviewRunCommand(version),
		command{
			use: "agents <task-id>", short: "List a task's agent reviews, marking those the worktree has changed since", args: cobra.ExactArgs(1),
			timeout: gitTimeout, method: "review.agent.list", result: func() any { return &[]supervisor.AgentReviewView{} },
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]int64{"task": id}, err
			},
			print: func(w io.Writer, r any) error {
				reviews := *r.(*[]supervisor.AgentReviewView)
				if len(reviews) == 0 {
					_, err := fmt.Fprintln(w, "No agent reviews. Run one with `narby review agent <task-id>`.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "ID\tRESULT\tBY\tSNAPSHOT\tRAN")
				for _, v := range reviews {
					result := v.State
					if v.Stale {
						result += " (stale)"
					}
					fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s ago\n", v.ID, result, reviewer(v), snapshot(v), time.Since(v.StartedAt).Round(time.Second))
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "findings <review-id>", short: "Show an agent review's findings", args: cobra.ExactArgs(1),
			timeout: gitTimeout, method: "review.agent.show", result: func() any { return &supervisor.AgentReviewView{} },
			params: idParams("review"),
			print: func(w io.Writer, r any) error {
				return printAgentReview(w, *r.(*supervisor.AgentReviewView))
			},
		}.build(version),
	}
}

func agentReviewRunCommand(version string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "agent <task-id>",
		Short: "Have the task's agent review its changes, read-only",
		Long: "Gives the task's provider the diff from the task's base commit to its worktree,\n" +
			"in a conversation separate from the task's chat, with read-only permissions: Codex\n" +
			"in its read-only sandbox, Claude Code in plan mode, Ollama without write_file or\n" +
			"run_command. Every approval the agent asks for is refused. No turn starts on the task\n" +
			"until the review ends. The findings are stored with the snapshot they reviewed and\n" +
			"show as stale once the worktree changes. With --json, writes one event per line.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			task, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var final *supervisor.AgentReviewView
			err = streamSupervisor(cmd, version, "review.agent", map[string]int64{"task": task}, func(raw json.RawMessage) error {
				var e supervisor.AgentReviewEvent
				if err := json.Unmarshal(raw, &e); err != nil {
					return err
				}
				if e.Review != nil {
					final = e.Review
				}
				if asJSON {
					return writeEvent(out, e)
				}
				switch {
				case e.Snapshot != nil:
					_, err = fmt.Fprintf(out, "Reviewing task %d's changes from %s to the worktree on %s with %s…\n",
						task, short(e.Snapshot.Base), short(e.Snapshot.Head), e.Snapshot.Provider)
				case e.Type == "progress":
					_, err = fmt.Fprintf(out, "  · %s\n", transcript.Clean(e.Text))
				case e.Review != nil:
					err = printAgentReview(out, *e.Review)
				}
				return err
			})
			if err != nil {
				return err
			}
			if final != nil && final.State != "completed" {
				return fmt.Errorf("the review %s", final.State)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write one JSON event per line")
	return cmd
}

func reviewer(v supervisor.AgentReviewView) string {
	if v.Model != "" {
		return v.Provider + " " + v.Model
	}
	return v.Provider
}

func snapshot(v supervisor.AgentReviewView) string {
	return short(v.Base) + ".." + short(v.Head) + "+worktree"
}

func printAgentReview(w io.Writer, v supervisor.AgentReviewView) error {
	fmt.Fprintf(w, "Review %d by %s of %s: %s\n", v.ID, reviewer(v), snapshot(v), v.State)
	if v.Error != "" {
		fmt.Fprintf(w, "  %s\n", transcript.Clean(v.Error))
	}
	if v.Stale {
		fmt.Fprintln(w, "Stale: the worktree has changed since this snapshot.")
	}
	if v.Findings == "" {
		return nil
	}
	_, err := fmt.Fprintf(w, "\n%s\n", strings.TrimRight(transcript.Clean(v.Findings), "\n"))
	return err
}
