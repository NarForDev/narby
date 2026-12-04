package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
)

// priorities are the names of task priorities 0 to 4.
var priorities = []string{"none", "low", "medium", "high", "urgent"}

func priorityName(p int) string {
	if p > 0 && p < len(priorities) {
		return priorities[p]
	}
	return "-"
}

func parsePriority(s string) (int, error) {
	if i := slices.Index(priorities, strings.ToLower(s)); i >= 0 {
		return i, nil
	}
	if i, err := strconv.Atoi(s); err == nil && i >= 0 && i < len(priorities) {
		return i, nil
	}
	return 0, fmt.Errorf("invalid priority %q: use %s", s, strings.Join(priorities, ", "))
}

func taskEditCommand(version string) *cobra.Command {
	var edit *cobra.Command // to see which flags were given
	var title, description, priority string
	var addLabels, removeLabels []string
	var addDeps, removeDeps []int64
	return command{
		use: "edit <task-id>", short: "Change a task's title, description, priority, labels or dependencies", args: cobra.ExactArgs(1),
		timeout: quickTimeout, method: "task.edit", result: newTask,
		flags: func(cmd *cobra.Command) {
			edit = cmd
			cmd.Flags().StringVar(&title, "title", "", "New title (the branch keeps its name)")
			cmd.Flags().StringVar(&description, "description", "", "New description; empty clears it")
			cmd.Flags().StringVar(&priority, "priority", "", "none, low, medium, high or urgent")
			cmd.Flags().StringArrayVar(&addLabels, "label", nil, "Add a label (repeatable)")
			cmd.Flags().StringArrayVar(&removeLabels, "unlabel", nil, "Remove a label (repeatable)")
			cmd.Flags().Int64SliceVar(&addDeps, "depends-on", nil, "Add a task to finish first (repeatable)")
			cmd.Flags().Int64SliceVar(&removeDeps, "no-depends-on", nil, "Remove a dependency (repeatable)")
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			if err != nil {
				return nil, err
			}
			if edit.Flags().NFlag() == 0 {
				return nil, usage(fmt.Errorf("nothing to change; see `narby task edit --help`"))
			}
			p := map[string]any{"id": id, "add_labels": addLabels, "remove_labels": removeLabels,
				"add_depends_on": addDeps, "remove_depends_on": removeDeps}
			if edit.Flags().Changed("title") {
				p["title"] = title
			}
			if edit.Flags().Changed("description") {
				p["description"] = description
			}
			if edit.Flags().Changed("priority") {
				if p["priority"], err = parsePriority(priority); err != nil {
					return nil, usage(err)
				}
			}
			return p, nil
		},
		print: func(w io.Writer, r any) error { return printTask(w, r.(*supervisor.TaskView)) },
	}.build(version)
}

// backlogState shows a task's state, and whether unfinished dependencies
// block it.
func backlogState(t supervisor.TaskView) string {
	if len(t.Blockers) > 0 {
		return t.State + ", blocked"
	}
	return t.State
}

func titleWithLabels(t supervisor.TaskView) string {
	if len(t.Labels) == 0 {
		return t.Title
	}
	return t.Title + " [" + strings.Join(t.Labels, ", ") + "]"
}

func ids(list []int64) string {
	s := make([]string, len(list))
	for i, id := range list {
		s[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(s, ", ")
}
