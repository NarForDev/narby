package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func newStack() any { return &supervisor.StackView{} }

func printStack(w io.Writer, r any) error {
	v := r.(*supervisor.StackView)
	for _, e := range v.Entries {
		mark := " "
		if e.Task == v.Task {
			mark = "*"
		}
		branch := e.Branch
		if branch == "" {
			branch = "(not started)"
		}
		state := ""
		if e.Behind > 0 {
			state = fmt.Sprintf("  %d commit(s) behind its parent: restack", e.Behind)
		}
		fmt.Fprintf(w, "%s %s#%d %s  %s%s\n", mark, strings.Repeat("  ", e.Depth), e.Task, transcript.Clean(e.Title), transcript.Clean(branch), state)
	}
	if v.Base != "" {
		_, err := fmt.Fprintf(w, "Task %d now updates from %s.\n", v.Task, transcript.Clean(v.Base))
		return err
	}
	return nil
}

// taskStackCommand is `narby task stack`: it declares the task a task builds on.
func taskStackCommand(version string) *cobra.Command {
	var on int64
	var off bool
	return command{
		use: "stack <task-id>", short: "Stack a task on another, so it starts from and updates from that task's branch",
		args: cobra.ExactArgs(1), timeout: quickTimeout, method: "stack.set", result: newStack, print: printStack,
		flags: func(cmd *cobra.Command) {
			cmd.Flags().Int64Var(&on, "on", 0, "The parent task")
			cmd.Flags().BoolVar(&off, "off", false, "Unstack the task")
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			switch {
			case err != nil:
			case off && on != 0:
				err = usage(fmt.Errorf("give --on <parent> or --off, not both"))
			case !off && on <= 0:
				err = usage(fmt.Errorf("give the parent task with --on <id>, or --off to unstack"))
			}
			return map[string]int64{"task": id, "parent": on}, err
		},
	}.build(version)
}

func stackCommand(version string) *cobra.Command {
	stack := &cobra.Command{
		Use: "stack", Short: "Show and update stacked tasks", Args: cobra.NoArgs,
		Long: "A stacked task builds on its parent task's branch (`narby task stack <id> --on <parent>`):\n" +
			"it starts from it, `narby update` merges from it, and its pull request targets it.\n" +
			"Nothing is rebased or force-pushed: restacking merges, and retargeting happens only\n" +
			"when you run it.",
	}
	taskID := func(args []string) (any, error) {
		id, err := parseID("task", args[0])
		return map[string]int64{"task": id}, err
	}
	stack.AddCommand(command{
		use: "show <task-id>", short: "Show the stack a task is in, and which tasks need a restack",
		args: cobra.ExactArgs(1), timeout: quickTimeout, method: "stack.show", result: newStack, print: printStack, params: taskID,
	}.build(version))

	var asJSON bool
	restack := &cobra.Command{
		Use:   "restack <task-id>",
		Short: "Merge each parent's branch into the task and the tasks stacked above it, in order",
		Long: "Updates the task from its parent (if it is stacked), then every task stacked above\n" +
			"it, parents first, each by merging its parent's branch like `narby update`. It stops\n" +
			"at the first task that conflicts, has uncommitted changes or is running a turn;\n" +
			"that task and those after it are left as they were.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			params, err := taskID(args)
			if err != nil {
				return err
			}
			var r supervisor.RestackResult
			if err := callSupervisor(cmd, version, 4*gitTimeout, "stack.restack", params, &r); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				if err := writeJSON(w, r); err != nil {
					return err
				}
			} else {
				for _, u := range r.Updated {
					fmt.Fprintf(w, "task %d: %s from %s (%s)\n", u.Task, strings.ReplaceAll(u.Result, "_", " "), transcript.Clean(u.Base), short(u.After))
				}
				for _, id := range r.Skipped {
					fmt.Fprintf(w, "task %d: skipped, not started\n", id)
				}
			}
			if r.Stopped != nil {
				return ipc.Errorf("conflict", "stopped at task %d: %s", r.Stopped.Task, transcript.Clean(r.Stopped.Reason))
			}
			return nil
		},
	}
	restack.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	stack.AddCommand(restack)

	var yes bool
	stack.AddCommand(command{
		use: "retarget <task-id>", short: "After the parent's pull request merged, move the task's pull request to the parent's base",
		args: cobra.ExactArgs(1), timeout: 4 * quickTimeout, method: "stack.retarget",
		result: func() any { return &supervisor.RetargetPlan{} },
		flags: func(cmd *cobra.Command) {
			cmd.Long = "Only once GitHub has merged the parent's pull request: changes the task's open\n" +
				"pull request's base to the parent's base with `gh pr edit --base`, and makes that\n" +
				"base the branch the task updates from, only with --yes; without it, only\n" +
				"previews. Run `narby update` afterwards to merge the new base."
			cmd.Flags().BoolVar(&yes, "yes", false, "Change the pull request base; without it, only preview")
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]any{"task": id, "confirm": yes}, err
		},
		print: func(w io.Writer, r any) error {
			p := r.(*supervisor.RetargetPlan)
			fmt.Fprintf(w, "Parent task %d's pull request #%d merged into %s.\n", p.Parent, p.ParentPR, transcript.Clean(p.NewBase))
			switch {
			case p.PR == 0:
				fmt.Fprintf(w, "Task %d has no open pull request to retarget.\n", p.Task)
			case p.PRBase == p.NewBase:
				fmt.Fprintf(w, "Pull request #%d already targets %s.\n", p.PR, transcript.Clean(p.NewBase))
			case p.EditedPRBase:
				fmt.Fprintf(w, "Pull request #%d now targets %s (was %s).\n", p.PR, transcript.Clean(p.NewBase), transcript.Clean(p.PRBase))
			default:
				fmt.Fprintf(w, "Pull request #%d would target %s (now %s).\n", p.PR, transcript.Clean(p.NewBase), transcript.Clean(p.PRBase))
			}
			if !p.Retargeted {
				_, err := fmt.Fprintf(w, "Retarget with: narby stack retarget %d --yes\n", p.Task)
				return err
			}
			_, err := fmt.Fprintf(w, "Task %d now updates from %s; run `narby update %d`.\n", p.Task, transcript.Clean(p.NewBase), p.Task)
			return err
		},
	}.build(version))
	return stack
}
