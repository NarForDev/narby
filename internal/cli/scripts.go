package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// shortDigest is how much of a scripts digest is shown and quoted to trust.
const shortDigest = 12

func scriptsCommand(version string) *cobra.Command {
	list := command{
		use: "scripts <repo-id>", short: "Review a repository's project scripts", args: cobra.ExactArgs(1),
		timeout: quickTimeout, method: "script.list", result: func() any { return &supervisor.RepoScripts{} },
		params: func(args []string) (any, error) {
			repo, err := parseID("repo", args[0])
			return map[string]int64{"repo": repo}, err
		},
		print: printScripts,
	}.build(version)
	list.Long = "Project scripts are named commands in .narby/config.json:\n\n" +
		"  {\"version\": 1, \"scripts\": {\n" +
		"    \"setup\":   {\"command\": [\"npm\", \"ci\"], \"timeout\": \"5m\"},\n" +
		"    \"cleanup\": {\"command\": [\"docker\", \"compose\", \"down\"]},\n" +
		"    \"seed\":    {\"command\": [\"npm\", \"run\", \"seed\"], \"dir\": \"server\"}\n" +
		"  }}\n\n" +
		"setup runs after `narby task start` creates a worktree and cleanup before\n" +
		"`narby workspace remove` removes it; run any script with `narby run <task-id> <name>`.\n" +
		"Scripts run in the task's worktree without a shell, with your privileges, and\n" +
		"with the configured env plus NARBY_TASK, NARBY_REPO, NARBY_REPO_ROOT and NARBY_WORKTREE.\n" +
		"They arrive with the repository, so none run until you trust them; any change\n" +
		"to the scripts or the shared env needs trusting again."
	list.AddCommand(command{
		use: "trust <repo-id> <digest>", short: "Trust the scripts you reviewed, identified by their digest", args: cobra.ExactArgs(2),
		timeout: quickTimeout, method: "script.trust", result: func() any { return &supervisor.RepoScripts{} },
		params: func(args []string) (any, error) {
			repo, err := parseID("repo", args[0])
			return map[string]any{"repo": repo, "digest": args[1]}, err
		},
		print: printLine("Trusted repo %d's scripts (%s).", func(r any) []any {
			s := r.(*supervisor.RepoScripts)
			return []any{s.Repo, s.Digest[:shortDigest]}
		}),
	}.build(version))
	return list
}

func printScripts(w io.Writer, r any) error {
	s := r.(*supervisor.RepoScripts)
	if len(s.Scripts) == 0 && len(s.Copy) == 0 {
		_, err := fmt.Fprintln(w, "No scripts. See `narby scripts --help` to add some to .narby/config.json.")
		return err
	}
	if len(s.Scripts) == 0 {
		fmt.Fprintln(w, "No scripts.")
	} else {
		t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(t, "SCRIPT\tDIR\tTIMEOUT\tCOMMAND")
		for _, script := range s.Scripts {
			dir := script.Dir
			if dir == "" {
				dir = "."
			}
			fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", script.Name, transcript.Clean(dir), script.TimeoutDuration(), commandLine(script.Command))
		}
		if err := t.Flush(); err != nil {
			return err
		}
	}
	if len(s.Copy) > 0 {
		fmt.Fprintf(w, "\nFiles copied into each new worktree (`narby copy preview %d` shows them):\n", s.Repo)
		for _, p := range s.Copy {
			fmt.Fprintf(w, "  %s\n", transcript.Clean(p))
		}
	}
	if len(s.Env) > 0 {
		names := make([]string, 0, len(s.Env))
		for name := range s.Env {
			names = append(names, name)
		}
		slices.Sort(names)
		fmt.Fprintln(w, "\nShared env:")
		for _, name := range names {
			fmt.Fprintf(w, "  %s=%s\n", name, transcript.Clean(s.Env[name]))
		}
	}
	short := s.Digest[:shortDigest]
	if s.Trusted {
		_, err := fmt.Fprintf(w, "\nTrusted (%s).\n", short)
		return err
	}
	_, err := fmt.Fprintf(w, "\nNot trusted: none of these run or copy until you trust them. After reviewing, run\n  narby scripts trust %d %s\n", s.Repo, short)
	return err
}

func runCommand(version string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "run <task-id> <script>",
		Short: "Run a project script in a task's worktree",
		Long: "Run a script from the repository's .narby/config.json in the task's worktree\n" +
			"(see `narby scripts --help`). Fails if the script does not pass. No agent turn\n" +
			"starts while it runs.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			task, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var run supervisor.ScriptRun
			err = streamSupervisor(cmd, version, "script.run", map[string]any{"task": task, "name": args[1]}, func(raw json.RawMessage) error {
				return json.Unmarshal(raw, &run)
			})
			if err != nil {
				return err
			}
			if asJSON {
				if err := writeJSON(out, run); err != nil {
					return err
				}
			} else {
				if output := strings.TrimRight(transcript.Clean(run.Output), "\n"); output != "" {
					fmt.Fprintln(out, output)
				}
				took := (time.Duration(run.DurationMS) * time.Millisecond).Round(10 * time.Millisecond)
				fmt.Fprintf(out, "%s %s in %s\n", run.Script, run.Outcome(), took)
			}
			if run.State != "passed" {
				return fmt.Errorf("%s %s", run.Script, run.Outcome())
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write the result as JSON")
	return cmd
}
