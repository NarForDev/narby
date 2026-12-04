package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func newPlan() any { return &store.Plan{} }

func taskIDParams(args []string) (any, error) {
	id, err := parseID("task", args[0])
	return map[string]int64{"task": id}, err
}

func planCommand(version string) *cobra.Command {
	plan := &cobra.Command{
		Use:   "plan",
		Short: "Have the agent propose a plan, read-only, before it changes anything",
		Long: "In plan mode a task's turns are read-only: Codex runs in its read-only sandbox, Claude Code in its\n" +
			"plan mode, and Ollama without the tools that write files or run commands. Ask for a plan with\n" +
			"`narby chat`, read it with `narby plan show`, and approve it: the next turn is given the plan to carry out.",
		Args: cobra.NoArgs,
	}
	plan.AddCommand(
		command{
			use: "start <task-id>", short: "Put a task in plan mode: its turns are read-only and propose a plan", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "plan.start", result: newPlan, params: taskIDParams,
			print: printLine("Task %[1]d is in plan mode: its turns are read-only until you approve a plan.\n"+
				"Ask for one with `narby chat %[1]d \"...\"`, then read it with `narby plan show %[1]d`, which says how to approve it.",
				func(r any) []any { return []any{r.(*store.Plan).TaskID} }),
		}.build(version),
		command{
			use: "show <task-id>", short: "Show a task's plan and whether it is approved", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "plan.show", result: newPlan, params: taskIDParams,
			print: func(w io.Writer, r any) error { return printPlan(w, r.(*store.Plan)) },
		}.build(version),
		command{
			use: "approve <task-id> <plan-id>", short: "Approve the plan `plan show` showed, by its id; the next turn carries it out",
			args: cobra.ExactArgs(2), timeout: quickTimeout, method: "plan.approve", result: func() any { return &supervisor.ApprovedPlan{} },
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"task": id, "id": args[1]}, err
			},
			print: func(w io.Writer, r any) error {
				p := r.(*supervisor.ApprovedPlan)
				if len(p.Delegated) == 0 {
					_, err := fmt.Fprintf(w, "Approved the plan for task %[1]d; plan mode is over. Your next message starts the work: `narby chat %[1]d \"go ahead\"`.\n", p.TaskID)
					return err
				}
				ids := make([]string, len(p.Delegated))
				for i, id := range p.Delegated {
					ids[i] = fmt.Sprint(id)
				}
				_, err := fmt.Fprintf(w, "Approved the plan for task %d and delegated tasks %s; at most %d run at once.\n"+
					"Their reports come back to task %d when all have ended. Follow them with `narby delegate list %d`.\n",
					p.TaskID, strings.Join(ids, ", "), supervisor.MaxRunningDelegations, p.TaskID, p.TaskID)
				return err
			},
		}.build(version),
		command{
			use: "cancel <task-id>", short: "Leave plan mode without approving a plan", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "plan.cancel", result: newPlan, params: taskIDParams,
			print: printLine("Task %d is no longer in plan mode; its plan was discarded.",
				func(r any) []any { return []any{r.(*store.Plan).TaskID} }),
		}.build(version),
	)
	return plan
}

func printPlan(w io.Writer, p *store.Plan) error {
	var state string
	switch p.State {
	case "planning":
		state = "plan mode (read-only turns); not approved"
	case "approved":
		state = "approved; the next turn carries it out"
	case "done":
		state = "approved and given to a turn"
	default:
		state = p.State
	}
	if _, err := fmt.Fprintf(w, "Task %d plan: %s\n", p.TaskID, state); err != nil {
		return err
	}
	if p.Text == "" {
		_, err := fmt.Fprintf(w, "No plan proposed yet. Ask for one with `narby chat %d \"...\"`.\n", p.TaskID)
		return err
	}
	if _, err := fmt.Fprintf(w, "\n%s\n", strings.TrimRight(transcript.Clean(p.Text), "\n")); err != nil {
		return err
	}
	if p.State == "planning" {
		_, err := fmt.Fprintf(w, "\nPlan %s. Approve it with `narby plan approve %d %s`.\n", p.ID, p.TaskID, p.ID)
		return err
	}
	_, err := fmt.Fprintf(w, "\nPlan %s.\n", p.ID)
	return err
}
