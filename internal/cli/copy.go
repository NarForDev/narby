package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
	"github.com/NarForDev/narby/internal/workspace"
)

func copyCommand(version string) *cobra.Command {
	var force bool
	cmd := command{
		use: "copy <task-id>", short: "Copy the repository's env and config files into a task's worktree", args: cobra.ExactArgs(1),
		timeout: gitTimeout, method: "copy.run", result: func() any { return &workspace.CopyResult{} },
		flags: func(cmd *cobra.Command) {
			cmd.Flags().BoolVar(&force, "force", false, "Replace the files the worktree has already")
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			return map[string]any{"task": id, "force": force}, err
		},
		print: func(w io.Writer, r any) error {
			_, err := fmt.Fprintln(w, capitalize(transcript.Clean(r.(*workspace.CopyResult).Summary()))+".")
			return err
		},
	}.build(version)
	cmd.Long = "Files git ignores, such as .env, are not in a new worktree. List the ones\n" +
		"tasks need in .narby/config.json, as paths or globs relative to the repository:\n\n" +
		"  {\"version\": 1, \"copy\": [\".env\", \"config/*.local.yml\"]}\n\n" +
		"`narby task start` copies them from the repository's checkout into each new\n" +
		"worktree, before the setup script runs; `narby copy <task-id>` copies them again,\n" +
		"keeping files the worktree has already unless --force. Only regular files git\n" +
		"does not track are copied, with their permissions. The agent can read copied\n" +
		"files: list secrets only if it needs them. The list arrives with the repository,\n" +
		"so nothing is copied until you trust it with `narby scripts trust`."
	cmd.AddCommand(command{
		use: "preview <repo-id>", short: "Show which files would be copied into new worktrees", args: cobra.ExactArgs(1),
		timeout: quickTimeout, method: "copy.preview", result: func() any { return &supervisor.CopyPreview{} },
		params: func(args []string) (any, error) {
			repo, err := parseID("repo", args[0])
			return map[string]int64{"repo": repo}, err
		},
		print: printCopyPreview,
	}.build(version))
	return cmd
}

func printCopyPreview(w io.Writer, r any) error {
	p := r.(*supervisor.CopyPreview)
	if len(p.Patterns) == 0 {
		_, err := fmt.Fprintln(w, "No files to copy. See `narby copy --help` to list some in .narby/config.json.")
		return err
	}
	fmt.Fprintf(w, "Repo %d copies into each new worktree:\n", p.Repo)
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, f := range p.Files {
		fmt.Fprintf(t, "  %s\t%s\t%04o\n", transcript.Clean(f.Path), size(f.Size), f.Mode.Perm())
	}
	for _, s := range p.Skipped {
		fmt.Fprintf(t, "  %s\tskipped: %s\t\n", transcript.Clean(s.Path), s.Reason)
	}
	for _, m := range p.Missing {
		fmt.Fprintf(t, "  %s\tnothing found\t\n", transcript.Clean(m))
	}
	if err := t.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(w, "\nThe agent can read copied files: list secrets only if it needs them.")
	if !p.Trusted {
		_, err := fmt.Fprintf(w, "Not trusted: nothing is copied until you review `narby scripts %d` and trust it.\n", p.Repo)
		return err
	}
	return nil
}

func size(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
