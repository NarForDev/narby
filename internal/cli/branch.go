package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/git"
	"github.com/NarForDev/suki/internal/supervisor"
	"github.com/NarForDev/suki/internal/transcript"
)

// remoteTimeout covers a push and the hooks it runs (git allows 5 minutes).
const remoteTimeout = 6 * time.Minute

func branchCommands(version string) []*cobra.Command {
	return []*cobra.Command{commitCommand(version), pushCommand(version), updateCommand(version)}
}

func commitCommand(version string) *cobra.Command {
	var message string
	var all, asJSON bool
	cmd := &cobra.Command{
		Use:   "commit <task-id>",
		Short: "Show a task worktree's changes, and commit them with -m",
		Long: "Without -m, shows what is staged, modified and untracked in the task's worktree.\n" +
			"With -m, shows that and commits what is staged, or every change with --all.\n" +
			"An empty commit is refused. Repository hooks run as they would for git.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			var st supervisor.BranchStatus
			if err := callSupervisor(cmd, version, quickTimeout, "git.status", map[string]int64{"task": id}, &st); err != nil {
				return err
			}
			if message == "" {
				if asJSON {
					return writeJSON(cmd.OutOrStdout(), st)
				}
				if err := printBranchStatus(cmd.OutOrStdout(), st); err != nil {
					return err
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "Commit with: suki commit", id, `-m "message" [--all]`)
				return err
			}
			if !asJSON {
				if err := printBranchStatus(cmd.OutOrStdout(), st); err != nil {
					return err
				}
			}
			var result supervisor.CommitResult
			params := map[string]any{"task": id, "message": message, "all": all}
			if err := callSupervisor(cmd, version, gitTimeout, "git.commit", params, &result); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Committed %s on %s: %d file(s)\n", short(result.Commit), result.Branch, len(result.Files))
			if err == nil && result.Notice != "" {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), forkWarning)
			}
			return err
		},
	}
	cmd.Flags().StringVarP(&message, "message", "m", "", "The commit message; without it, only show the changes")
	cmd.Flags().BoolVar(&all, "all", false, "Stage every change first, untracked files included (not gitignored ones)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}

func printBranchStatus(w io.Writer, st supervisor.BranchStatus) error {
	on := st.Branch
	if on == "" {
		on = "a detached HEAD"
	}
	fmt.Fprintf(w, "Task %d's worktree is on %s", st.Task, on)
	if st.Branch != st.TaskBranch {
		fmt.Fprintf(w, " (its branch is %s)", st.TaskBranch)
	}
	fmt.Fprintln(w)
	if st.Operation != "" {
		fmt.Fprintf(w, "A %s is unfinished.\n", st.Operation)
	}
	section := func(title string, changes []git.Change) {
		if len(changes) == 0 {
			return
		}
		fmt.Fprintf(w, "%s:\n", title)
		for _, c := range changes {
			fmt.Fprintf(w, "  %s %s\n", c.Status, transcript.Clean(c.Path))
		}
	}
	section("Staged", st.Staged)
	section("Not staged", st.Unstaged)
	var untracked, conflicted []git.Change
	for _, p := range st.Untracked {
		untracked = append(untracked, git.Change{Path: p, Status: "?"})
	}
	for _, p := range st.Conflicted {
		conflicted = append(conflicted, git.Change{Path: p, Status: "U"})
	}
	section("Untracked", untracked)
	section("Conflicted", conflicted)
	if st.Clean() {
		fmt.Fprintln(w, "No changes.")
	}
	return nil
}

func pushCommand(version string) *cobra.Command {
	var remote string
	var force, dryRun, asJSON bool
	cmd := &cobra.Command{
		Use:   "push <task-id>",
		Short: "Show and push a task's branch to the branch of the same name on a remote",
		Long: "Shows the remote, the branch and the commits the remote does not have (as of the\n" +
			"last fetch), then pushes. It never forces unless you give --force, and then only\n" +
			"with --force-with-lease on the remote commit it showed.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			params := map[string]any{"task": id, "remote": remote, "force": force, "dry_run": true}
			var plan supervisor.PushPlan
			if err := callSupervisor(cmd, version, quickTimeout, "git.push", params, &plan); err != nil {
				return err
			}
			if !asJSON {
				printPushPlan(cmd.OutOrStdout(), plan, force)
			}
			if !dryRun {
				params["dry_run"], params["expect_head"] = false, plan.Head
				plan = supervisor.PushPlan{}
				if err := callSupervisor(cmd, version, remoteTimeout, "git.push", params, &plan); err != nil {
					return err
				}
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), plan)
			}
			if plan.Pushed {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Pushed %s to %s at %s\n", plan.Branch, plan.Remote, short(plan.Head))
			}
			return err
		},
	}
	cmd.Flags().StringVar(&remote, "remote", "origin", "The remote to push to")
	cmd.Flags().BoolVar(&force, "force", false, "Replace the remote branch, if it is still where the preview shows (--force-with-lease)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only show what would be pushed")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}

func printPushPlan(w io.Writer, p supervisor.PushPlan, force bool) {
	target := p.Remote + "/" + p.Branch
	if p.RemoteHead == "" {
		fmt.Fprintf(w, "%s is a new branch on %s.\n", p.Branch, p.Remote)
	} else {
		fmt.Fprintf(w, "%s is at %s (as of the last fetch).\n", target, short(p.RemoteHead))
	}
	fmt.Fprintf(w, "%d commit(s) to push from %s (%s):\n", p.Ahead, p.Branch, short(p.Head))
	for _, c := range p.Commits {
		fmt.Fprintf(w, "  %s %s\n", short(c.Commit), transcript.Clean(c.Subject))
	}
	if p.Ahead > len(p.Commits) {
		fmt.Fprintf(w, "  ... and %d more\n", p.Ahead-len(p.Commits))
	}
	if p.Behind > 0 {
		verb := "would be refused; use --force to replace them"
		if force {
			verb = "will be replaced (with a lease)"
		}
		fmt.Fprintf(w, "%s has %d commit(s) the task branch lacks: the push %s.\n", target, p.Behind, verb)
	}
}

func updateCommand(version string) *cobra.Command {
	var base string
	return command{
		use: "update <task-id>", short: "Merge the task's base branch into its branch",
		args: cobra.ExactArgs(1), timeout: gitTimeout, method: "git.update",
		result: func() any { return &supervisor.UpdateResult{} },
		flags: func(cmd *cobra.Command) {
			cmd.Long = "Merges the branch the task started from (or --base) into the task's branch.\n" +
				"Suki merges rather than rebases: a pushed task branch keeps its commits, so the\n" +
				"next push needs no force. The worktree must have no uncommitted changes. If the\n" +
				"merge conflicts, it is aborted, nothing changes, and the files are listed."
			cmd.Flags().StringVar(&base, "base", "", "The branch to merge; the task's recorded base if not given")
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]any{"task": id, "base": base}, err
		},
		print: func(w io.Writer, r any) error {
			u := r.(*supervisor.UpdateResult)
			var err error
			switch u.Result {
			case "up_to_date":
				_, err = fmt.Fprintf(w, "%s already has everything in %s\n", u.Branch, u.Base)
			case "fast_forward":
				_, err = fmt.Fprintf(w, "Fast-forwarded %s to %s (%s)\n", u.Branch, u.Base, short(u.After))
			default:
				_, err = fmt.Fprintf(w, "Merged %s into %s: %s\n", u.Base, u.Branch, short(u.After))
			}
			return err
		},
	}.build(version)
}
