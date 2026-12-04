package cli

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func taskInstructionsCommand(version string) *cobra.Command {
	return command{
		use: "instructions <task-id>", short: "Show the repository instruction files the task's agent loads", args: cobra.ExactArgs(1),
		timeout: quickTimeout, method: "task.instructions", result: func() any { return &supervisor.TaskInstructions{} },
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]int64{"task": id}, err
		},
		print: func(w io.Writer, r any) error { return printInstructions(w, r.(*supervisor.TaskInstructions)) },
	}.build(version)
}

func printInstructions(w io.Writer, in *supervisor.TaskInstructions) error {
	fmt.Fprintf(w, "Task %d (%s) in %s\n", in.Task, in.Provider, transcript.Clean(in.Worktree))
	if len(in.Files) == 0 {
		fmt.Fprintln(w, "No instruction files in the worktree.")
	} else {
		t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(t, "FILE\tBYTES\tLOADED BY")
		for _, f := range in.Files {
			if f.Error != "" {
				fmt.Fprintf(t, "%s\t-\tNarby could not read it: %s\n", transcript.Clean(f.Path), transcript.Clean(f.Error))
				continue
			}
			by := f.LoadedBy
			if by == "narby" {
				by = "Narby (added to the agent's instructions)"
			}
			if f.Truncated {
				by += ", cut to the 32 KiB limit"
			}
			if f.Changed {
				by += ", changed in this task"
			}
			fmt.Fprintf(t, "%s\t%d\t%s\n", transcript.Clean(f.Path), f.Bytes, by)
		}
		if err := t.Flush(); err != nil {
			return err
		}
	}
	for _, n := range in.Notes {
		if _, err := fmt.Fprintln(w, "· "+n); err != nil {
			return err
		}
	}
	return nil
}
