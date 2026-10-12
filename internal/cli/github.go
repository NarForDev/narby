package cli

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/supervisor"
	"github.com/NarForDev/suki/internal/transcript"
)

func githubCommands(version string) []*cobra.Command {
	return []*cobra.Command{ciCommand(version), githubCommand(version)}
}

func ciCommand(version string) *cobra.Command {
	return command{
		use: "ci <task-id>", short: "Show the CI checks on a task's branch, through your gh sign-in",
		// The timeout allows for up to four gh requests.
		args: cobra.ExactArgs(1), timeout: 5 * quickTimeout, method: "github.ci",
		result: func() any { return &supervisor.CIStatus{} },
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]int64{"task": id}, err
		},
		print: func(w io.Writer, r any) error { return printCI(w, r.(*supervisor.CIStatus)) },
	}.build(version)
}

// forkWarning is shown wherever a task's fork code may run with the user's privileges.
const forkWarning = "Notice: this task starts from code in a fork: checks, scripts and commit hooks run it with your privileges."

// printForkNotice warns if a task's source is a pull request from a fork.
func printForkNotice(w io.Writer, src *store.TaskSource) error {
	if src == nil || !src.FromFork {
		return nil
	}
	_, err := fmt.Fprintln(w, forkWarning)
	return err
}

// warnIfFork writes the fork notice to stderr before running task's code;
// a failure to look the task up is left to the command itself.
func warnIfFork(cmd *cobra.Command, version string, task int64) {
	var t supervisor.TaskView
	if callSupervisor(cmd, version, quickTimeout, "task.show", map[string]int64{"id": task}, &t) == nil {
		printForkNotice(cmd.ErrOrStderr(), t.Source)
	}
}

func printCI(w io.Writer, ci *supervisor.CIStatus) error {
	fmt.Fprintf(w, "CI for %s (%s): %s\n", ci.Branch, short(ci.Head), ci.State)
	if ci.Reason != "" {
		fmt.Fprintf(w, "  %s\n", transcript.Clean(ci.Reason))
	}
	if ci.PR != nil {
		fmt.Fprintf(w, "Pull request #%d (%s): %s\n", ci.PR.Number, ci.PR.State, transcript.Clean(ci.PR.URL))
	}
	if ci.Note != "" {
		fmt.Fprintf(w, "Note: %s\n", transcript.Clean(ci.Note))
	}
	if len(ci.Checks) == 0 {
		return nil
	}
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(t, "STATE\tCHECK\tLINK")
	for _, c := range ci.Checks {
		name := c.Name
		if c.Workflow != "" && c.Workflow != c.Name {
			name = c.Workflow + " / " + c.Name
		}
		fmt.Fprintf(t, "%s\t%s\t%s\n", c.State, transcript.Clean(name), transcript.Clean(c.Link))
	}
	return t.Flush()
}

func githubCommand(version string) *cobra.Command {
	gh := &cobra.Command{Use: "github", Short: "Inspect Suki's use of your GitHub CLI (gh) sign-in", Args: cobra.NoArgs}
	var repo int64
	gh.AddCommand(command{
		use: "status", short: "Show whether gh is installed and, separately, signed in", args: cobra.NoArgs,
		timeout: quickTimeout, method: "github.status", result: func() any { return &supervisor.GitHubStatus{} },
		flags: func(cmd *cobra.Command) {
			cmd.Flags().Int64Var(&repo, "repo", 0, "A registered repository: check the GitHub host and repository of its origin")
		},
		params: func([]string) (any, error) { return map[string]int64{"repo": repo}, nil },
		print: func(w io.Writer, r any) error {
			st := r.(*supervisor.GitHubStatus)
			if st.Repo != "" {
				fmt.Fprintf(w, "Repository: %s\n", st.Repo)
			}
			if !st.Installed {
				fmt.Fprintln(w, "gh:         not installed")
			} else {
				fmt.Fprintf(w, "gh:         installed at %s\n", st.Path)
			}
			switch {
			case st.Auth == nil:
				fmt.Fprintln(w, "Signed in:  unknown")
			case st.Auth.SignedIn:
				fmt.Fprintf(w, "Signed in:  yes, as %s on %s\n", transcript.Clean(st.Auth.Login), st.Auth.Host)
			default:
				fmt.Fprintf(w, "Signed in:  no (%s)\n", transcript.Clean(st.Auth.Detail))
			}
			if st.Detail != "" {
				fmt.Fprintf(w, "            %s\n", transcript.Clean(st.Detail))
			}
			return nil
		},
	}.build(version))
	gh.AddCommand(githubWatchCommands(version)...)
	return gh
}
