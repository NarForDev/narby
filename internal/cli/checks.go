package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// failureLines is how much of a check's output is shown when it does not pass.
const failureLines = 20

func checkCommand(version string) *cobra.Command {
	check := &cobra.Command{
		Use:   "check",
		Short: "Run a repository's tests, builds and linters in task worktrees",
		Long: "A check is a named command stored per repository, such as `go test ./...`. It runs\n" +
			"in a task's worktree without a shell. A result is stale once the worktree changes.",
		Args: cobra.NoArgs,
	}
	var timeout time.Duration
	check.AddCommand(
		command{
			use: "add <repo-id> <name> -- <command> [args...]", short: "Add a check to a repository",
			args: func(cmd *cobra.Command, args []string) error {
				if cmd.ArgsLenAtDash() != 2 || len(args) < 3 {
					return usage(errors.New("usage: narby check add <repo-id> <name> -- <command> [args...]"))
				}
				return nil
			},
			timeout: quickTimeout, method: "check.add", result: func() any { return &store.Check{} },
			flags: func(cmd *cobra.Command) {
				cmd.Flags().DurationVar(&timeout, "timeout", 0, "Kill the check after this long (default 10m, at most 2h)")
			},
			params: func(args []string) (any, error) {
				repo, err := parseID("repo", args[0])
				return map[string]any{"repo": repo, "name": args[1], "argv": args[2:], "timeout_ms": timeout.Milliseconds()}, err
			},
			print: printLine("Added check %d (%s): %s", func(r any) []any {
				c := r.(*store.Check)
				return []any{c.ID, c.Name, commandLine(c.Argv)}
			}),
		}.build(version),
		command{
			use: "list <repo-id>", short: "List a repository's checks", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "check.list", result: func() any { return &[]store.Check{} },
			params: func(args []string) (any, error) {
				repo, err := parseID("repo", args[0])
				return map[string]int64{"repo": repo}, err
			},
			print: func(w io.Writer, r any) error {
				checks := *r.(*[]store.Check)
				if len(checks) == 0 {
					_, err := fmt.Fprintln(w, "No checks. Add one with `narby check add <repo-id> <name> -- <command>`.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "ID\tNAME\tTIMEOUT\tCOMMAND")
				for _, c := range checks {
					fmt.Fprintf(t, "%d\t%s\t%s\t%s\n", c.ID, c.Name, time.Duration(c.TimeoutMS)*time.Millisecond, commandLine(c.Argv))
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "remove <check-id>", short: "Remove a check and its results", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "check.remove", result: func() any { return &store.Check{} }, params: idParams("check"),
			print: printLine("Removed check %d (%s)", func(r any) []any {
				c := r.(*store.Check)
				return []any{c.ID, c.Name}
			}),
		}.build(version),
		checkRunCommand(version),
		command{
			use: "results <task-id>", short: "Show each check's latest result on a task", args: cobra.ExactArgs(1),
			timeout: gitTimeout, method: "check.results", result: func() any { return &[]supervisor.CheckStatus{} },
			params: func(args []string) (any, error) {
				task, err := parseID("task", args[0])
				return map[string]int64{"task": task}, err
			},
			print: func(w io.Writer, r any) error {
				statuses := *r.(*[]supervisor.CheckStatus)
				if len(statuses) == 0 {
					_, err := fmt.Fprintln(w, "The task's repository has no checks.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "CHECK\tRESULT\tTOOK\tRAN")
				for _, s := range statuses {
					if s.Run == nil {
						fmt.Fprintf(t, "%s\tnot run\t\t\n", s.Name)
						continue
					}
					result := outcome(*s.Run)
					if s.Stale {
						result += " (stale: the worktree changed since)"
					}
					fmt.Fprintf(t, "%s\t%s\t%s\t%s ago\n", s.Name, result, took(*s.Run), time.Since(s.Run.StartedAt).Round(time.Second))
				}
				return t.Flush()
			},
		}.build(version),
	)
	return check
}

func checkRunCommand(version string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "run <task-id> [name...]",
		Short: "Run checks in a task's worktree",
		Long: "Run the named checks, or every check of the task's repository, one at a time in\n" +
			"the task's worktree. Fails if any check does not pass. No agent turn starts while\n" +
			"checks run. With --json, writes one result per line.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			task, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var t supervisor.TaskView
			known := callSupervisor(cmd, version, quickTimeout, "task.show", map[string]int64{"id": task}, &t) == nil
			if known {
				printForkNotice(cmd.ErrOrStderr(), t.Source)
			}
			// Say what runs only if the supervisor will run it: it refuses unknown
			// names, or a repository without checks, before running any.
			if !asJSON && known && hasChecks(cmd, version, t.ProjectID, args[1:]) {
				which := "every check"
				if len(args) > 1 {
					which = strings.Join(args[1:], ", ")
				}
				fmt.Fprintf(out, "Running %s in task %d's worktree…\n", which, task)
			}
			var ran, failed int
			err = streamSupervisor(cmd, version, "check.run", map[string]any{"task": task, "names": args[1:]}, func(raw json.RawMessage) error {
				var run store.CheckRun
				if err := json.Unmarshal(raw, &run); err != nil {
					return err
				}
				ran++
				if run.State != "passed" {
					failed++
				}
				if asJSON {
					return writeEvent(out, run)
				}
				return printRun(out, run)
			})
			if err != nil {
				return err
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d checks did not pass", failed, ran)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write one JSON result per line")
	return cmd
}

// hasChecks reports whether the repository has checks, including every one
// named.
func hasChecks(cmd *cobra.Command, version string, repo int64, names []string) bool {
	var checks []store.Check
	if callSupervisor(cmd, version, quickTimeout, "check.list", map[string]int64{"repo": repo}, &checks) != nil {
		return false
	}
	have := map[string]bool{}
	for _, c := range checks {
		have[c.Name] = true
	}
	for _, name := range names {
		if !have[name] {
			return false
		}
	}
	return len(checks) > 0
}

func printRun(w io.Writer, run store.CheckRun) error {
	mark := "✓"
	if run.State != "passed" {
		mark = "✗"
	}
	if _, err := fmt.Fprintf(w, "%s %s %s in %s\n", mark, run.CheckName, outcome(run), took(run)); err != nil {
		return err
	}
	if run.State == "passed" {
		return nil
	}
	lines := strings.Split(strings.TrimRight(transcript.Clean(run.Output), "\n"), "\n")
	if len(lines) > failureLines {
		fmt.Fprintf(w, "  │ … %d earlier lines; see `narby check results %d --json`\n", len(lines)-failureLines, run.TaskID)
		lines = lines[len(lines)-failureLines:]
	}
	for _, line := range lines {
		if _, err := fmt.Fprintf(w, "  │ %s\n", line); err != nil {
			return err
		}
	}
	return nil
}

func outcome(run store.CheckRun) string {
	switch {
	case run.State == "failed" && run.ExitCode != nil:
		return fmt.Sprintf("failed (exit %d)", *run.ExitCode)
	case run.State == "timed_out":
		return "timed out"
	case run.State == "error":
		return "could not run"
	}
	return run.State
}

func took(run store.CheckRun) string {
	return (time.Duration(run.DurationMS) * time.Millisecond).Round(10 * time.Millisecond).String()
}

// commandLine shows argv as one line, quoting arguments that need it.
func commandLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = arg
		if arg == "" || strings.ContainsAny(arg, " \t\"'\\") {
			parts[i] = strconv.Quote(arg)
		}
	}
	return transcript.Clean(strings.Join(parts, " "))
}
