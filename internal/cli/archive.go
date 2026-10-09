package cli

import (
	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/supervisor"
)

func archiveCommands(version string) []*cobra.Command {
	return []*cobra.Command{
		command{
			use: "archive <task-id>", short: "Hide a task from lists; its worktree, branch and chat are kept", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "task.archive", result: newTask, params: idParams("task"),
			print: printLine("Archived task %d. Its worktree is kept; remove it with `suki workspace remove %d`.", func(r any) []any {
				t := r.(*supervisor.TaskView)
				return []any{t.ID, t.ID}
			}),
		}.build(version),
		command{
			use: "restore <task-id>", short: "Show an archived task in lists again", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "task.restore", result: newTask, params: idParams("task"),
			print: printLine("Restored task %d", func(r any) []any { return []any{r.(*supervisor.TaskView).ID} }),
		}.build(version),
	}
}
