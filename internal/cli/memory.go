package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/transcript"
)

func memoryCommand(version string) *cobra.Command {
	memory := &cobra.Command{
		Use:   "memory",
		Short: "Keep notes that every agent working in a repository is given",
		Long: "Repository memory holds short notes, such as decisions and conventions, from you and\n" +
			"from agents (Ollama and Claude Code agents keep them with their remember tool). Every\n" +
			"turn of every task in the repository is given the newest notes, whatever its provider.",
		Args: cobra.NoArgs,
	}
	var query string
	memory.AddCommand(
		command{
			use: "add <repo-id> <text>", short: "Keep a note for the repository's agents", args: cobra.ExactArgs(2),
			timeout: quickTimeout, method: "memory.add", result: func() any { return &store.Memory{} },
			params: func(args []string) (any, error) {
				repo, err := parseID("repo", args[0])
				return map[string]any{"project": repo, "text": args[1]}, err
			},
			print: printLine("Kept note %d.", func(r any) []any { return []any{r.(*store.Memory).ID} }),
		}.build(version),
		command{
			use: "list <repo-id> [query]", short: "List the repository's notes, newest first, or those containing query",
			args: cobra.RangeArgs(1, 2), timeout: quickTimeout, method: "memory.list", result: func() any { return &[]store.Memory{} },
			params: func(args []string) (any, error) {
				repo, err := parseID("repo", args[0])
				query = strings.Join(args[1:], "")
				return map[string]any{"project": repo, "query": query}, err
			},
			print: func(w io.Writer, r any) error {
				notes := *r.(*[]store.Memory)
				if len(notes) == 0 && query != "" {
					_, err := fmt.Fprintf(w, "No notes contain %q.\n", query)
					return err
				}
				if len(notes) == 0 {
					_, err := fmt.Fprintln(w, "No notes. Keep one with `narby memory add <repo-id> <text>`.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "ID\tFROM\tADDED\tNOTE")
				for _, n := range notes {
					from := n.Source
					if n.TaskID != 0 {
						from = fmt.Sprintf("%s (task %d)", n.Source, n.TaskID)
					}
					fmt.Fprintf(t, "%d\t%s\t%s\t%s\n", n.ID, from, n.CreatedAt.Local().Format(time.DateOnly), transcript.Clean(n.Text))
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "forget <repo-id> <note-id>", short: "Delete a note", args: cobra.ExactArgs(2),
			timeout: quickTimeout, method: "memory.remove", result: func() any { return &map[string]int64{} },
			params: func(args []string) (any, error) {
				repo, err := parseID("repo", args[0])
				if err != nil {
					return nil, err
				}
				id, err := parseID("note", args[1])
				return map[string]any{"project": repo, "id": id}, err
			},
			print: printLine("Forgot note %d.", func(r any) []any { return []any{(*r.(*map[string]int64))["removed"]} }),
		}.build(version),
	)
	return memory
}
