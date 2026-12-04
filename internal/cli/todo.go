package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/transcript"
)

func todoCommand(version string) *cobra.Command {
	todo := &cobra.Command{
		Use: "todo", Short: "Track a task's merge-blocking todos", Args: cobra.NoArgs,
		Long: "An open blocking todo makes `narby pr merge` refuse. It does not stop a merge on\n" +
			"GitHub or with gh directly: enforcing it there needs a GitHub-side rule or check.",
	}
	var nonBlocking bool
	newTodo := func() any { return &store.Todo{} }
	printTodo := func(verb string) func(io.Writer, any) error {
		return func(w io.Writer, r any) error {
			t := r.(*store.Todo)
			_, err := fmt.Fprintf(w, "%s todo %d on task %d: %s\n", verb, t.ID, t.TaskID, transcript.Clean(t.Text))
			return err
		}
	}
	taskAndTodo := func(args []string) (any, error) {
		task, err := parseID("task", args[0])
		if err != nil {
			return nil, err
		}
		id, err := parseID("todo", args[1])
		return map[string]int64{"task": task, "id": id}, err
	}
	todo.AddCommand(
		command{
			use: "add <task-id> <text>...", short: "Add a todo that blocks Narby's merge until done",
			args: cobra.MinimumNArgs(2), timeout: quickTimeout, method: "todo.add", result: newTodo,
			flags: func(cmd *cobra.Command) {
				cmd.Flags().BoolVar(&nonBlocking, "non-blocking", false, "Track it without blocking the merge")
			},
			params: func(args []string) (any, error) {
				task, err := parseID("task", args[0])
				return map[string]any{"task": task, "text": strings.Join(args[1:], " "), "non_blocking": nonBlocking}, err
			},
			print: printTodo("Added"),
		}.build(version),
		command{
			use: "list <task-id>", short: "List a task's todos", args: cobra.ExactArgs(1), timeout: quickTimeout,
			method: "todo.list", result: func() any { return &[]store.Todo{} },
			params: func(args []string) (any, error) {
				task, err := parseID("task", args[0])
				return map[string]int64{"task": task}, err
			},
			print: func(w io.Writer, r any) error { return printTodos(w, *r.(*[]store.Todo)) },
		}.build(version),
		command{
			use: "done <task-id> <todo-id>", short: "Mark a todo done", args: cobra.ExactArgs(2), timeout: quickTimeout,
			method: "todo.done", result: newTodo, params: taskAndTodo, print: printTodo("Finished"),
		}.build(version),
		command{
			use: "rm <task-id> <todo-id>", short: "Delete a todo", args: cobra.ExactArgs(2), timeout: quickTimeout,
			method: "todo.rm", result: newTodo, params: taskAndTodo, print: printTodo("Removed"),
		}.build(version),
	)
	return todo
}

func printTodos(w io.Writer, todos []store.Todo) error {
	if len(todos) == 0 {
		_, err := fmt.Fprintln(w, "No todos.")
		return err
	}
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(t, "ID\tSTATE\tBLOCKS MERGE\tTODO")
	for _, td := range todos {
		state, blocks := "open", "no"
		if td.DoneAt != nil {
			state = "done"
		}
		if td.Blocking {
			blocks = "yes"
		}
		fmt.Fprintf(t, "%d\t%s\t%s\t%s\n", td.ID, state, blocks, transcript.Clean(td.Text))
	}
	return t.Flush()
}
