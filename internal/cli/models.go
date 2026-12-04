package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func modelsCommand(version string) *cobra.Command {
	var provider string
	return command{
		use: "models", short: "List the models and reasoning efforts each provider offers", args: cobra.NoArgs,
		timeout: quickTimeout, method: "provider.models", result: func() any { return &[]supervisor.ProviderModels{} },
		flags: func(cmd *cobra.Command) {
			cmd.Flags().StringVar(&provider, "provider", "", "Only this provider: codex, claude or ollama")
		},
		params: func([]string) (any, error) { return map[string]string{"provider": provider}, nil },
		print:  func(w io.Writer, r any) error { return printModels(w, *r.(*[]supervisor.ProviderModels)) },
	}.build(version)
}

// printModels writes what providers report about their models. Their text
// is sanitized: it comes from the providers.
func printModels(w io.Writer, providers []supervisor.ProviderModels) error {
	for i, p := range providers {
		if i > 0 {
			fmt.Fprintln(w)
		}
		switch {
		case p.Error != "":
			fmt.Fprintf(w, "%s: could not list models: %s\n", p.Provider, transcript.Clean(p.Error))
			continue
		case !p.Listed:
			fmt.Fprintf(w, "%s: cannot list its models; any model name is passed on for %s to accept or refuse\n", p.Provider, p.Provider)
			continue
		}
		fmt.Fprintf(w, "%s:\n", p.Provider)
		t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(t, "  MODEL\tNAME\tEFFORTS\tPERSONALITIES")
		for _, m := range p.Models {
			id := transcript.Clean(m.ID)
			if m.Default {
				id += " (default)"
			}
			efforts := make([]string, len(m.Efforts))
			for i, e := range m.Efforts {
				efforts[i] = transcript.Clean(e)
				if e == m.DefaultEffort {
					efforts[i] += "*"
				}
			}
			fmt.Fprintf(t, "  %s\t%s\t%s\t%s\n", id, transcript.Clean(m.Name), orDash(strings.Join(efforts, " ")),
				orDash(transcript.Clean(strings.Join(m.Personalities, " "))))
		}
		if err := t.Flush(); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(w, "\n* the model's default effort. Choose a task's with `narby task set <id> --model M --effort E`.")
	return err
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// settingFlags are --model, --effort and --personality.
type settingFlags struct{ model, effort, personality string }

func (f *settingFlags) add(cmd *cobra.Command, empty string) {
	cmd.Flags().StringVar(&f.model, "model", "", "The `model` for the task's turns (see narby models)"+empty)
	cmd.Flags().StringVar(&f.effort, "effort", "", "Reasoning effort the model accepts"+empty)
	cmd.Flags().StringVar(&f.personality, "personality", "", "A personality profile (see narby personality list)"+empty)
}

func taskSetCommand(version string) *cobra.Command {
	var set *cobra.Command // to see which flags were given
	var f settingFlags
	return command{
		use: "set <task-id>", short: "Choose a task's model, effort or personality for its next turns", args: cobra.ExactArgs(1),
		timeout: quickTimeout, method: "task.settings.set", result: func() any { return &supervisor.TaskSettings{} },
		flags: func(cmd *cobra.Command) {
			set = cmd
			f.add(cmd, `; "" resets it to the provider's default`)
		},
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[0])
			if err != nil {
				return nil, err
			}
			p := map[string]any{"task": id}
			for name, value := range map[string]string{"model": f.model, "effort": f.effort, "personality": f.personality} {
				if set.Flags().Changed(name) {
					p[name] = value
				}
			}
			if len(p) == 1 {
				return nil, usage(fmt.Errorf("nothing to change; give --model, --effort or --personality"))
			}
			return p, nil
		},
		print: func(w io.Writer, r any) error {
			s := r.(*supervisor.TaskSettings)
			_, err := fmt.Fprintf(w, "Task %d's next turns: %s\n", s.Task, s.Label())
			return err
		},
	}.build(version)
}
