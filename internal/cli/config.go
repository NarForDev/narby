package cli

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func configCommand(version string) *cobra.Command {
	cmd := command{
		use: "config <repo-id>", short: "Show a repository's shared and local configuration", args: cobra.ExactArgs(1),
		timeout: quickTimeout, method: "config.show", result: func() any { return &supervisor.RepoConfig{} },
		params: func(args []string) (any, error) {
			repo, err := parseID("repo", args[0])
			return map[string]int64{"repo": repo}, err
		},
		print: printConfig,
	}.build(version)
	cmd.Long = "Narby reads .narby/config.json from the repository's checkout (never from a task's\n" +
		"worktree, where an agent could change it). Commit it to share it. Machine-specific\n" +
		"and secret values go in the local file in Narby's state directory, which overrides\n" +
		"the shared one. Local values are never shown. Scripts and copied files need\n" +
		"`narby scripts trust` before they run or are copied.\n\n" +
		"  {\"version\": 1,\n" +
		"   \"env\": {\"NODE_ENV\": \"development\"},\n" +
		"   \"scripts\": {\"setup\": {\"command\": [\"npm\", \"ci\"], \"timeout\": \"5m\"},\n" +
		"               \"seed\": {\"command\": [\"npm\", \"run\", \"seed\"], \"dir\": \"server\"}},\n" +
		"   \"copy\": [\".env\", \"config/*.local.yml\"]}"
	return cmd
}

func printConfig(w io.Writer, r any) error {
	c := r.(*supervisor.RepoConfig)
	found := func(ok bool) string {
		if ok {
			return ""
		}
		return "  (none)"
	}
	fmt.Fprintf(w, "Shared: %s%s\nLocal:  %s%s\n", c.SharedPath, found(c.SharedFound), c.LocalPath, found(c.LocalFound))
	if len(c.Env) == 0 {
		_, err := fmt.Fprintln(w, "\nNo environment variables.")
		return err
	}
	fmt.Fprintln(w)
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(t, "ENV\tFROM\tVALUE")
	for _, v := range c.Env {
		value := transcript.Clean(v.Value)
		if v.Source == "local" {
			value = "(hidden)"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\n", v.Name, v.Source, value)
	}
	return t.Flush()
}
