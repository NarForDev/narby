package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/supervisor"
	"github.com/NarForDev/suki/internal/transcript"
)

// prCommand is the pull request group. The merge command lives here; other
// pull request commands join the same group.
func prCommand(version string) *cobra.Command {
	pr := &cobra.Command{Use: "pr", Short: "Work with a task's pull request through your gh sign-in", Args: cobra.NoArgs}
	pr.AddCommand(prMergeCommand(version))
	return pr
}

func prMergeCommand(version string) *cobra.Command {
	var squash, merge, rebase, auto, deleteBranch, yes, asJSON bool
	cmd := &cobra.Command{
		Use:   "merge <task-id>",
		Short: "Preview, and with --yes ask GitHub to merge, the task branch's pull request",
		Long: "Shows the pull request whose head is the task's branch: its state, whether it can\n" +
			"merge, its review decision, its CI checks and the task's open blocking todos.\n" +
			"With --yes and a method, asks GitHub to merge it with `gh pr merge`, only if its\n" +
			"head is still the one shown. Suki refuses while blocking todos are open or the\n" +
			"pull request is closed, merged or a draft. GitHub enforces branch protection and\n" +
			"your permissions: Suki never uses --admin, and shows GitHub's refusal as it is.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			method := ""
			for name, set := range map[string]bool{"squash": squash, "merge": merge, "rebase": rebase} {
				if set && method != "" {
					return usage(fmt.Errorf("choose one of --squash, --merge and --rebase"))
				}
				if set {
					method = name
				}
			}
			params := map[string]any{"task": id, "method": method, "auto": auto, "delete_branch": deleteBranch, "dry_run": true}
			var plan supervisor.MergePlan
			if err := callSupervisor(cmd, version, 6*quickTimeout, "github.merge", params, &plan); err != nil {
				return err
			}
			if !asJSON {
				printMergePlan(cmd.OutOrStdout(), plan)
			}
			if !yes {
				if asJSON {
					return writeJSON(cmd.OutOrStdout(), plan)
				}
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Merge with: suki pr merge %d --squash|--merge|--rebase [--auto] [--delete-branch] --yes\n", id)
				return err
			}
			params["dry_run"], params["expect_head"] = false, plan.PR.Head
			params["expect_number"], params["expect_base"] = plan.PR.Number, plan.PR.Base
			plan = supervisor.MergePlan{}
			if err := callSupervisor(cmd, version, 6*quickTimeout, "github.merge", params, &plan); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), plan)
			}
			verb := "GitHub merged"
			if plan.Auto {
				verb = "GitHub will merge, once its requirements are met,"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s pull request #%d (%s)\n", verb, plan.PR.Number, plan.Method)
			if plan.Output != "" {
				fmt.Fprintln(cmd.OutOrStdout(), transcript.Clean(plan.Output))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&squash, "squash", false, "Squash the commits into one")
	cmd.Flags().BoolVar(&merge, "merge", false, "Merge with a merge commit")
	cmd.Flags().BoolVar(&rebase, "rebase", false, "Rebase the commits onto the base")
	cmd.Flags().BoolVar(&auto, "auto", false, "Let GitHub merge once required reviews and checks pass")
	cmd.Flags().BoolVar(&deleteBranch, "delete-branch", false, "Delete the branch on GitHub after the merge (never the local one)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Merge after the preview; without it, only preview")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}

func printMergePlan(w io.Writer, p supervisor.MergePlan) {
	pr := p.PR
	draft := ""
	if pr.Draft {
		draft = ", draft"
	}
	fmt.Fprintf(w, "Pull request #%d (%s%s): %s\n", pr.Number, transcript.Clean(strings.ToLower(pr.State)), draft, transcript.Clean(pr.URL))
	fmt.Fprintf(w, "  %s into %s at %s\n", transcript.Clean(p.Branch), transcript.Clean(pr.Base), short(pr.Head))
	fmt.Fprintf(w, "  Mergeable: %s (%s)\n", lower(pr.Mergeable, "unknown"), lower(pr.MergeState, "unknown"))
	fmt.Fprintf(w, "  Review:    %s\n", lower(strings.ReplaceAll(pr.ReviewDecision, "_", " "), "none required"))
	fmt.Fprintf(w, "  CI:        %s", transcript.Clean(p.CI.State))
	if p.CI.Reason != "" {
		fmt.Fprintf(w, " (%s)", transcript.Clean(p.CI.Reason))
	}
	fmt.Fprintln(w)
	for _, c := range p.CI.Checks {
		if c.State != "pass" && c.State != "skipping" {
			fmt.Fprintf(w, "    %s %s\n", transcript.Clean(c.State), transcript.Clean(c.Name))
		}
	}
	if len(p.Todos) == 0 {
		fmt.Fprintln(w, "  Todos:     none blocking")
	} else {
		fmt.Fprintf(w, "  Todos:     %d open, blocking:\n", len(p.Todos))
		for _, t := range p.Todos {
			fmt.Fprintf(w, "    %d %s\n", t.ID, transcript.Clean(t.Text))
		}
	}
	for _, n := range p.Notes {
		fmt.Fprintf(w, "Note: %s\n", transcript.Clean(n))
	}
	for _, r := range p.Refusals {
		fmt.Fprintf(w, "Suki will not merge: %s\n", transcript.Clean(r))
	}
}

func lower(s, empty string) string {
	if s == "" {
		return empty
	}
	return transcript.Clean(strings.ToLower(s))
}
