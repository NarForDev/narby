package cli

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/transcript"
)

// placeholder is a snippet parameter: {{name}}, spaces allowed inside.
var placeholder = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_-]*)\s*\}\}`)

func newSnippet() any { return &store.Snippet{} }

func snippetCommand(version string) *cobra.Command {
	snippet := &cobra.Command{
		Use:   "snippet",
		Short: "Save reusable prompts with {{parameters}}",
		Long: "A snippet is a named prompt. Write {{name}} where a value goes and fill it in with\n" +
			"`narby chat <task-id> --snippet <name> --set name=value`.",
		Args: cobra.NoArgs,
	}
	var add *cobra.Command // to read its standard input
	var query string
	snippet.AddCommand(
		command{
			use: "add <name> <text>", short: "Save a snippet (text - reads standard input)", args: cobra.ExactArgs(2),
			timeout: quickTimeout, method: "snippet.add", result: newSnippet,
			flags: func(cmd *cobra.Command) { add = cmd },
			params: func(args []string) (any, error) {
				body := args[1]
				if body == "-" {
					data, err := io.ReadAll(io.LimitReader(add.InOrStdin(), 1<<20))
					if err != nil {
						return nil, err
					}
					body = string(data)
				}
				return map[string]string{"name": args[0], "body": body}, nil
			},
			print: func(w io.Writer, r any) error {
				sn := r.(*store.Snippet)
				_, err := fmt.Fprintf(w, "Saved snippet %s%s\n", sn.Name, paramList(sn.Body))
				return err
			},
		}.build(version),
		command{
			use: "list [query]", short: "List snippets, or those whose name or text contains query", args: cobra.MaximumNArgs(1),
			timeout: quickTimeout, method: "snippet.list", result: func() any { return &[]store.Snippet{} },
			params: func(args []string) (any, error) {
				query = strings.Join(args, "")
				return map[string]string{"query": query}, nil
			},
			print: func(w io.Writer, r any) error {
				snippets := *r.(*[]store.Snippet)
				if len(snippets) == 0 && query != "" {
					_, err := fmt.Fprintf(w, "No snippets match %q.\n", query)
					return err
				}
				if len(snippets) == 0 {
					_, err := fmt.Fprintln(w, "No snippets. Save one with `narby snippet add <name> <text>`.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "NAME\tPARAMETERS\tTEXT")
				for _, sn := range snippets {
					first, _, _ := strings.Cut(strings.TrimSpace(transcript.Clean(sn.Body)), "\n")
					if len(first) > 60 {
						first = first[:57] + "…"
					}
					fmt.Fprintf(t, "%s\t%s\t%s\n", sn.Name, strings.Join(params(sn.Body), ", "), first)
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "show <name>", short: "Show a snippet", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "snippet.show", result: newSnippet,
			params: func(args []string) (any, error) { return map[string]string{"name": args[0]}, nil },
			print: func(w io.Writer, r any) error {
				_, err := fmt.Fprintln(w, strings.TrimRight(transcript.Clean(r.(*store.Snippet).Body), "\n"))
				return err
			},
		}.build(version),
		command{
			use: "rm <name>", short: "Remove a snippet", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "snippet.remove", result: newSnippet,
			params: func(args []string) (any, error) { return map[string]string{"name": args[0]}, nil },
			print:  printLine("Removed snippet %s", func(r any) []any { return []any{r.(*store.Snippet).Name} }),
		}.build(version),
	)
	return snippet
}

// params returns a snippet's parameter names in order of first use.
func params(body string) []string {
	var names []string
	for _, m := range placeholder.FindAllStringSubmatch(body, -1) {
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	return names
}

func paramList(body string) string {
	if p := params(body); len(p) > 0 {
		return " with parameters " + strings.Join(p, ", ")
	}
	return ""
}

// fill replaces each {{name}} in body with its value from sets ("name=value").
// Every parameter needs a value, and every value a parameter. Values are
// inserted as they are: braces inside them are not expanded.
func fill(name, body string, sets []string) (string, error) {
	values := map[string]string{}
	for _, set := range sets {
		k, v, ok := strings.Cut(set, "=")
		if !ok || !placeholder.MatchString("{{"+k+"}}") {
			return "", usage(fmt.Errorf("invalid --set %q: use name=value", set))
		}
		values[k] = v
	}
	wanted := params(body)
	var missing []string
	for _, p := range wanted {
		if _, ok := values[p]; !ok {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return "", usage(fmt.Errorf("snippet %s needs --set for: %s", name, strings.Join(missing, ", ")))
	}
	for k := range values {
		if !slices.Contains(wanted, k) {
			return "", usage(fmt.Errorf("snippet %s has no parameter %q (it has: %s)", name, k, strings.Join(wanted, ", ")))
		}
	}
	return placeholder.ReplaceAllStringFunc(body, func(m string) string {
		return values[placeholder.FindStringSubmatch(m)[1]]
	}), nil
}

// promptFlags adds the flags that build a chat message from more than its
// text, and composes the message.
type promptFlags struct {
	snippet string
	sets    []string
	attach  []string
}

func (p *promptFlags) addFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&p.snippet, "snippet", "", "Start the message with this snippet")
	cmd.Flags().StringArrayVar(&p.sets, "set", nil, "A snippet parameter: name=value (repeatable)")
	cmd.Flags().StringArrayVar(&p.attach, "attach", nil,
		"Inline a file from the task's worktree, path[:start-end] relative to its root, or - for standard input (repeatable)")
}

// message returns the message to send: the filled snippet, the text and the
// attachments, each if given. send is false if none is.
func (p *promptFlags) message(cmd *cobra.Command, version string, task int64, text []string) (msg string, send bool, err error) {
	if p.snippet == "" && len(p.sets) > 0 {
		return "", false, usage(errors.New("--set needs --snippet"))
	}
	var parts []string
	if p.snippet != "" {
		var sn store.Snippet
		if err := callSupervisor(cmd, version, quickTimeout, "snippet.show", map[string]string{"name": p.snippet}, &sn); err != nil {
			return "", false, err
		}
		filled, err := fill(sn.Name, sn.Body, p.sets)
		if err != nil {
			return "", false, err
		}
		parts = append(parts, strings.TrimRight(filled, "\n"))
	}
	if len(text) > 0 && text[0] != "" {
		parts = append(parts, text[0])
	}
	for _, spec := range p.attach {
		a, err := attachment(cmd, version, task, spec)
		if err != nil {
			return "", false, err
		}
		parts = append(parts, a)
	}
	msg, send = strings.Join(parts, "\n\n"), p.snippet != "" || len(text) > 0 || len(p.attach) > 0
	if send && strings.TrimSpace(msg) == "" {
		return "", false, usage(errors.New("the message is empty"))
	}
	return msg, send, nil
}
