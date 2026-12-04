package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

const (
	quickTimeout = 30 * time.Second
	// gitTimeout covers a checkout of a large repository (git allows 10 minutes).
	gitTimeout = 15 * time.Minute
)

// command is one supervisor request with text and JSON output.
type command struct {
	use, short string
	args       cobra.PositionalArgs
	timeout    time.Duration
	method     string
	params     func(args []string) (any, error)
	// print writes the human-readable form of result.
	print  func(w io.Writer, result any) error
	result func() any
	flags  func(*cobra.Command)
}

func (c command) build(version string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use: c.use, Short: c.short, Args: c.args,
		RunE: func(cmd *cobra.Command, args []string) error {
			params, err := c.params(args)
			if err != nil {
				return err
			}
			result := c.result()
			if err := callSupervisor(cmd, version, c.timeout, c.method, params, result); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return c.print(cmd.OutOrStdout(), result)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	if c.flags != nil {
		c.flags(cmd)
	}
	return cmd
}

func parseID(kind, arg string) (int64, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || id <= 0 {
		return 0, usage(fmt.Errorf("invalid %s id %q", kind, arg))
	}
	return id, nil
}

func idParams(kind string) func([]string) (any, error) {
	return func(args []string) (any, error) {
		id, err := parseID(kind, args[0])
		return map[string]int64{"id": id}, err
	}
}

func newTask() any    { return &supervisor.TaskView{} }
func newProject() any { return &supervisor.ProjectView{} }
func newMap() any     { return &map[string]any{} }
func printLine(format string, field func(any) []any) func(io.Writer, any) error {
	return func(w io.Writer, result any) error {
		_, err := fmt.Fprintf(w, format+"\n", field(result)...)
		return err
	}
}

func repoCommand(version string) *cobra.Command {
	repo := &cobra.Command{Use: "repo", Short: "Register local git repositories", Args: cobra.NoArgs}
	repo.AddCommand(
		command{
			use: "add <path>", short: "Register the repository containing path", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "project.add", result: newProject,
			params: func(args []string) (any, error) {
				path, err := filepath.Abs(args[0]) // the supervisor has its own working directory
				return map[string]string{"path": path}, err
			},
			print: printLine("Registered repo %d: %s (%s)", func(r any) []any {
				p := r.(*supervisor.ProjectView)
				return []any{p.ID, p.Name, p.Root}
			}),
		}.build(version),
		command{
			use: "list", short: "List registered repositories", args: cobra.NoArgs,
			timeout: quickTimeout, method: "project.list", result: func() any { return &[]supervisor.ProjectView{} },
			params: func([]string) (any, error) { return nil, nil },
			print: func(w io.Writer, r any) error {
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "ID\tNAME\tROOT")
				for _, p := range *r.(*[]supervisor.ProjectView) {
					root := p.Root
					if p.Missing {
						root += "  (missing)"
					}
					fmt.Fprintf(t, "%d\t%s\t%s\n", p.ID, p.Name, root)
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "remove <repo-id>", short: "Unregister a repository and delete its tasks (files are untouched)", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "project.remove", result: newMap, params: idParams("repo"),
			print: printLine("Unregistered; deleted %v task(s). No files were changed.", func(r any) []any {
				return []any{(*r.(*map[string]any))["deleted_tasks"]}
			}),
		}.build(version),
	)
	return repo
}

func taskCommand(version string) *cobra.Command {
	task := &cobra.Command{Use: "task", Short: "Plan tasks and start them in isolated worktrees", Args: cobra.NoArgs}
	var objective, base, provider, preset string
	var criteria []string
	var archived bool
	var label, sortBy string
	var settings settingFlags
	var fromBranch, issueBase string
	var fromPR, fromIssue int
	goalFlags := func(cmd *cobra.Command) {
		cmd.Flags().StringVar(&objective, "objective", "", "What the task must achieve")
		cmd.Flags().StringArrayVar(&criteria, "criterion", nil, "A completion criterion (repeatable)")
	}
	task.AddCommand(
		command{
			use: "new <repo-id> [title]", short: "Add a task to the backlog", args: cobra.RangeArgs(1, 2),
			timeout: gitTimeout, method: "task.create", result: newTask,
			flags: func(cmd *cobra.Command) {
				goalFlags(cmd)
				cmd.Flags().StringVar(&provider, "provider", "", "The agent the task works with: codex (default), claude or ollama")
				cmd.Flags().StringVar(&preset, "preset", "", "A preset choosing the agent and its settings (not with --model, --effort or --personality)")
				settings.add(cmd, "; the provider's default if not given")
				cmd.Flags().StringVar(&fromBranch, "from-branch", "", "Start the task from this branch, and update it from there")
				cmd.Flags().IntVar(&fromPR, "from-pr", 0, "Start from this pull request's head, fetched with your gh sign-in; its title and body go to the agent as untrusted context")
				cmd.Flags().IntVar(&fromIssue, "from-issue", 0, "Take this issue's title and body (via gh) as untrusted context for the agent; needs --base")
				cmd.Flags().StringVar(&issueBase, "base", "", "With --from-issue: the branch the task starts from and is updated from")
			},
			params: func(args []string) (any, error) {
				repo, err := parseID("repo", args[0])
				title := ""
				if len(args) == 2 {
					title = args[1]
				} else if err == nil && fromPR == 0 && fromIssue == 0 {
					err = usage(fmt.Errorf("give the task a title (only --from-pr and --from-issue supply one)"))
				}
				return map[string]any{"project": repo, "title": title, "objective": objective, "criteria": criteria, "provider": provider,
					"preset": preset, "model": settings.model, "effort": settings.effort, "personality": settings.personality,
					"from_branch": fromBranch, "from_pr": fromPR, "from_issue": fromIssue, "base": issueBase}, err
			},
			print: func(w io.Writer, r any) error {
				t := r.(*supervisor.TaskView)
				fmt.Fprintf(w, "Created task %d in the backlog: %s\n", t.ID, transcript.Clean(t.Title))
				return printForkNotice(w, t.Source)
			},
		}.build(version),
		command{
			use: "list", short: "Show every task and its workspace", args: cobra.NoArgs,
			timeout: quickTimeout, method: "task.list", result: func() any { return &[]supervisor.TaskView{} },
			flags: func(cmd *cobra.Command) {
				cmd.Flags().BoolVar(&archived, "archived", false, "Show archived tasks instead")
				cmd.Flags().StringVar(&label, "label", "", "Only tasks with this label")
				cmd.Flags().StringVar(&sortBy, "sort", "id", "id, or priority (highest first)")
			},
			params: func([]string) (any, error) {
				return map[string]any{"archived": archived, "label": label, "sort": sortBy}, nil
			},
			print: func(w io.Writer, r any) error {
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "ID\tREPO\tSTATE\tWORKSPACE\tPRIORITY\tTITLE")
				for _, task := range *r.(*[]supervisor.TaskView) {
					fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s\t%s\n", task.ID, task.ProjectName, backlogState(task), workspaceLabel(task),
						priorityName(task.Priority), titleWithLabels(task))
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "show <task-id>", short: "Show a task's goal, progress, and workspace", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "task.show", result: newTask, params: idParams("task"),
			print: func(w io.Writer, r any) error { return printTask(w, r.(*supervisor.TaskView)) },
		}.build(version),
		command{
			use: "start <task-id>", short: "Create the task's worktree and branch", args: cobra.ExactArgs(1),
			timeout: gitTimeout, method: "task.start", result: newTask,
			flags: func(cmd *cobra.Command) {
				cmd.Flags().StringVar(&base, "base", "", "Commit or branch a new task branch starts from (default HEAD, or the branch, pull request or issue base the task came from)")
			},
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"id": id, "base": base}, err
			},
			print: func(w io.Writer, r any) error {
				t := r.(*supervisor.TaskView)
				if _, err := fmt.Fprintf(w, "Task %d started on branch %s\n%s\n", t.ID, t.Workspace.Branch, t.Workspace.Path); err != nil {
					return err
				}
				if t.Notice != "" {
					if _, err := fmt.Fprintln(w, capitalize(transcript.Clean(t.Notice))+"."); err != nil {
						return err
					}
				}
				if t.Copied == nil {
					return nil
				}
				_, err := fmt.Fprintln(w, capitalize(transcript.Clean(t.Copied.Summary()))+".")
				return err
			},
		}.build(version),
		command{
			use: "done <task-id>", short: "Mark a task done (its workspace is kept)", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "task.done", result: newTask, params: idParams("task"),
			print: printLine("Task %d is done", func(r any) []any { return []any{r.(*supervisor.TaskView).ID} }),
		}.build(version),
		command{
			use: "goal <task-id>", short: "Replace a task's objective and criteria", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "goal.set", result: newTask, flags: goalFlags,
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"id": id, "objective": objective, "criteria": criteria}, err
			},
			print: func(w io.Writer, r any) error { return printTask(w, r.(*supervisor.TaskView)) },
		}.build(version),
		command{
			use: "note <task-id> <text>", short: "Append a progress note", args: cobra.ExactArgs(2),
			timeout: quickTimeout, method: "goal.progress", result: newTask,
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"id": id, "note": args[1]}, err
			},
			print: printLine("Noted on task %d", func(r any) []any { return []any{r.(*supervisor.TaskView).ID} }),
		}.build(version),
	)
	task.AddCommand(archiveCommands(version)...)
	task.AddCommand(taskEditCommand(version))
	task.AddCommand(taskSetCommand(version))
	task.AddCommand(taskInstructionsCommand(version))
	task.AddCommand(taskStackCommand(version))
	return task
}

func workspaceCommand(version string) *cobra.Command {
	ws := &cobra.Command{Use: "workspace", Short: "Manage task worktrees", Args: cobra.NoArgs}
	var discardIgnored, skipCleanup bool
	ws.AddCommand(command{
		use: "remove <task-id>", short: "Remove a task's clean worktree; its branch is kept", args: cobra.ExactArgs(1),
		timeout: gitTimeout, method: "workspace.remove", result: newTask,
		flags: func(cmd *cobra.Command) {
			cmd.Flags().BoolVar(&discardIgnored, "discard-ignored", false, "Also delete gitignored files (such as .env or build output)")
			cmd.Flags().BoolVar(&skipCleanup, "skip-cleanup", false, "Do not run the repository's cleanup script")
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]any{"id": id, "discard_ignored": discardIgnored, "skip_cleanup": skipCleanup}, err
		},
		print: printLine("Removed the worktree for task %d; branch %s is kept", func(r any) []any {
			t := r.(*supervisor.TaskView)
			return []any{t.ID, t.Workspace.Branch}
		}),
	}.build(version))
	return ws
}

func workspaceLabel(t supervisor.TaskView) string {
	switch {
	case t.Workspace == nil:
		return "-"
	case t.WorkspaceMissing:
		return "missing"
	}
	return t.Workspace.State
}

func printTask(w io.Writer, t *supervisor.TaskView) error {
	fmt.Fprintf(w, "Task %d: %s\n", t.ID, transcript.Clean(t.Title))
	printForkNotice(w, t.Source)
	fmt.Fprintf(w, "Repo:      %s (%s)\n", t.ProjectName, t.ProjectRoot)
	fmt.Fprintf(w, "State:     %s\n", t.State)
	if t.ArchivedAt != nil {
		fmt.Fprintf(w, "Archived:  %s\n", t.ArchivedAt.Local().Format(time.DateTime))
	}
	if t.Priority > 0 {
		fmt.Fprintf(w, "Priority:  %s\n", priorityName(t.Priority))
	}
	if len(t.Labels) > 0 {
		fmt.Fprintf(w, "Labels:    %s\n", strings.Join(t.Labels, ", "))
	}
	if len(t.DependsOn) > 0 {
		fmt.Fprintf(w, "Needs:     tasks %s", ids(t.DependsOn))
		if len(t.Blockers) > 0 {
			fmt.Fprintf(w, " (not done: %s)", ids(t.Blockers))
		}
		fmt.Fprintln(w)
	}
	if t.Settings != nil {
		fmt.Fprintf(w, "Agent:     %s\n", t.Settings.Label())
	}
	if s := t.Source; s != nil {
		switch s.Kind {
		case "branch":
			fmt.Fprintf(w, "From:      branch %s\n", s.HeadRef)
		case "pr", "issue":
			kind := map[string]string{"pr": "pull request", "issue": "issue"}[s.Kind]
			fmt.Fprintf(w, "From:      %s #%d: %s\n           %s\n", kind, s.Number, transcript.Clean(s.Title), transcript.Clean(s.URL))
		}
		if s.BaseRef != "" {
			fmt.Fprintf(w, "Base:      %s (narby update merges it)\n", s.BaseRef)
		}
	}
	if t.Description != "" {
		fmt.Fprintf(w, "\n%s\n\n", t.Description)
	}
	if t.Workspace != nil {
		fmt.Fprintf(w, "Workspace: %s on %s\n           %s\n", workspaceLabel(*t), t.Workspace.Branch, t.Workspace.Path)
		if t.Workspace.Error != "" {
			fmt.Fprintf(w, "Error:     %s\n", transcript.Clean(t.Workspace.Error)) // git's output
		}
	}
	if t.Goal != nil {
		if t.Goal.Objective != "" {
			fmt.Fprintf(w, "Objective: %s\n", t.Goal.Objective)
		}
		for _, c := range t.Goal.Criteria {
			mark := " "
			if c.Met {
				mark = "x"
			}
			fmt.Fprintf(w, "  [%s] %s\n", mark, c.Text)
		}
	}
	for _, n := range t.Progress {
		fmt.Fprintf(w, "  %s  %s\n", n.At.Local().Format(time.DateTime), n.Note)
	}
	return nil
}
