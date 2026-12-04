package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
)

func archiveCommands(version string) []*cobra.Command {
	return []*cobra.Command{
		command{
			use: "archive <task-id>", short: "Hide a task from lists; its worktree, branch and chat are kept", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "task.archive", result: newTask, params: idParams("task"),
			print: func(w io.Writer, r any) error {
				t := r.(*supervisor.TaskView)
				if t.Workspace == nil || t.WorkspaceMissing {
					_, err := fmt.Fprintf(w, "Archived task %d.\n", t.ID)
					return err
				}
				_, err := fmt.Fprintf(w, "Archived task %d. Its worktree is kept; remove it with `narby workspace remove %d`.\n", t.ID, t.ID)
				return err
			},
		}.build(version),
		command{
			use: "restore <task-id>", short: "Show an archived task in lists again", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "task.restore", result: newTask, params: idParams("task"),
			print: printLine("Restored task %d", func(r any) []any { return []any{r.(*supervisor.TaskView).ID} }),
		}.build(version),
	}
}
