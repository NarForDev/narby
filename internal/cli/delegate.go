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

func newLeadView() any { return &supervisor.LeadView{} }

func delegateCommand(version string) *cobra.Command {
	delegate := &cobra.Command{
		Use:   "delegate",
		Short: "Let a task's plans hand parts of its work to other agents",
		Long: "A task with delegation on is a lead: in plan mode its agent may list parts of the work\n" +
			"for other agents (codex, claude or ollama, any model) in its plan. Approving the plan\n" +
			"creates a task for each part, stacked on the lead so its branch starts from the lead's,\n" +
			fmt.Sprintf("and runs them, at most %d at once. Narby commits each one's work on its branch and,\n", supervisor.MaxRunningDelegations) +
			"once all have ended, sends their reports to the lead, whose next turn merges them.\n" +
			"Delegated tasks cannot delegate further.",
		Args: cobra.NoArgs,
	}
	set := func(on bool) func([]string) (any, error) {
		return func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]any{"task": id, "on": on}, err
		}
	}
	delegate.AddCommand(
		command{
			use: "on <task-id>", short: "Let the task's plans delegate", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "delegate.set", result: newLeadView, params: set(true),
			print: printLine("Task %[1]d may delegate. Start plan mode with `narby plan start %[1]d`; its agent is told how.",
				func(r any) []any { return []any{r.(*supervisor.LeadView).Task} }),
		}.build(version),
		command{
			use: "off <task-id>", short: "Stop the task's plans delegating", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "delegate.set", result: newLeadView, params: set(false),
			print: printLine("Task %d no longer delegates; tasks it delegated keep running.",
				func(r any) []any { return []any{r.(*supervisor.LeadView).Task} }),
		}.build(version),
		command{
			use: "list <task-id>", short: "Show the tasks a lead delegated and how they went", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "delegate.list", result: newLeadView, params: taskIDParams,
			print: func(w io.Writer, r any) error {
				v := r.(*supervisor.LeadView)
				state := "off"
				if v.Lead {
					state = "on"
				}
				fmt.Fprintf(w, "Task %d: delegation %s\n", v.Task, state)
				if len(v.Children) == 0 {
					_, err := fmt.Fprintln(w, "No delegated tasks.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "TASK\tTITLE\tSTATE\tREPORTED\tREPORT")
				for _, c := range v.Children {
					first, _, _ := strings.Cut(strings.TrimSpace(transcript.Clean(c.Result)), "\n")
					if len(first) > 60 {
						first = first[:57] + "…"
					}
					fmt.Fprintf(t, "%d\t%s\t%s\t%t\t%s\n", c.TaskID, transcript.Clean(c.Title), c.State, c.Reported, first)
				}
				return t.Flush()
			},
		}.build(version),
	)
	return delegate
}
