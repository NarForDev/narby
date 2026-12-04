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

func newPersonality() any { return &store.Personality{} }

func personalityCommand(version string) *cobra.Command {
	personality := &cobra.Command{
		Use:   "personality",
		Short: "Named instruction profiles for agents",
		Long: "A personality is a named profile of instructions. `narby task set <task-id> --personality <name>`\n" +
			"gives it to the task's agent through the provider's own instruction channel: Codex's developer\n" +
			"instructions, Claude Code's appended system prompt, or the Ollama model's system prompt.",
		Args: cobra.NoArgs,
	}
	var add *cobra.Command // to read its standard input
	personality.AddCommand(
		command{
			use: "add <name> <instructions>", short: "Save a personality (instructions - reads standard input)", args: cobra.ExactArgs(2),
			timeout: quickTimeout, method: "personality.add", result: newPersonality,
			flags: func(cmd *cobra.Command) { add = cmd },
			params: func(args []string) (any, error) {
				text := args[1]
				if text == "-" {
					data, err := io.ReadAll(io.LimitReader(add.InOrStdin(), 1<<20))
					if err != nil {
						return nil, err
					}
					text = string(data)
				}
				return map[string]string{"name": args[0], "instructions": text}, nil
			},
			print: printLine("Saved personality %s; use it with `narby task set <task-id> --personality %[1]s`",
				func(r any) []any { return []any{r.(*store.Personality).Name} }),
		}.build(version),
		command{
			use: "list", short: "List personalities", args: cobra.NoArgs,
			timeout: quickTimeout, method: "personality.list", result: func() any { return &[]store.Personality{} },
			params: func([]string) (any, error) { return nil, nil },
			print: func(w io.Writer, r any) error {
				list := *r.(*[]store.Personality)
				if len(list) == 0 {
					_, err := fmt.Fprintln(w, "No personalities. Save one with `narby personality add <name> <instructions>`.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "NAME\tINSTRUCTIONS")
				for _, p := range list {
					first, _, _ := strings.Cut(strings.TrimSpace(transcript.Clean(p.Instructions)), "\n")
					if len(first) > 60 {
						first = first[:57] + "…"
					}
					fmt.Fprintf(t, "%s\t%s\n", p.Name, first)
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "show <name>", short: "Show a personality's instructions", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "personality.show", result: newPersonality,
			params: func(args []string) (any, error) { return map[string]string{"name": args[0]}, nil },
			print: func(w io.Writer, r any) error {
				_, err := fmt.Fprintln(w, strings.TrimRight(transcript.Clean(r.(*store.Personality).Instructions), "\n"))
				return err
			},
		}.build(version),
		command{
			use: "rm <name>", short: "Remove a personality", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "personality.remove", result: newPersonality,
			params: func(args []string) (any, error) { return map[string]string{"name": args[0]}, nil },
			print: printLine("Removed personality %s; tasks that use it fail to start turns until their personality is changed",
				func(r any) []any { return []any{r.(*store.Personality).Name} }),
		}.build(version),
	)
	return personality
}
