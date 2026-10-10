package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/supervisor"
)

// maxPresetFile bounds a preset file to import; real ones are a few KB.
const maxPresetFile = 256 << 10

func newPreset() any { return &store.Preset{} }

func presetCommand(version string) *cobra.Command {
	preset := &cobra.Command{
		Use:   "preset",
		Short: "Save named provider settings: model, effort and personality",
		Long: "A preset names a provider and the settings its turns use. Start a task with\n" +
			"`suki task new <repo-id> <title> --preset <name>` or apply one to an existing task\n" +
			"with `suki preset apply`. Export and import share presets as JSON; they hold no credentials.",
		Args: cobra.NoArgs,
	}
	var add store.Preset
	preset.AddCommand(
		command{
			use: "add <name>", short: "Save a preset", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "preset.add", result: newPreset,
			flags: func(cmd *cobra.Command) {
				cmd.Flags().StringVar(&add.Provider, "provider", "", "The agent: codex or claude (required)")
				cmd.Flags().StringVar(&add.Model, "model", "", "Model; the provider's default if unset")
				cmd.Flags().StringVar(&add.Effort, "effort", "", "Reasoning effort; the model's default if unset")
				cmd.Flags().StringVar(&add.Personality, "personality", "", "Personality; the default if unset")
				cmd.Flags().StringVar(&add.Description, "description", "", "A short note on what the preset is for")
				cmd.MarkFlagRequired("provider")
			},
			params: func(args []string) (any, error) {
				p := add
				p.Name = args[0]
				return p, nil
			},
			print: printLine("Saved preset %s", func(r any) []any { return []any{r.(*store.Preset).Name} }),
		}.build(version),
		command{
			use: "list", short: "List presets", args: cobra.NoArgs,
			timeout: quickTimeout, method: "preset.list", result: func() any { return &[]store.Preset{} },
			params: func([]string) (any, error) { return nil, nil },
			print: func(w io.Writer, r any) error {
				presets := *r.(*[]store.Preset)
				if len(presets) == 0 {
					_, err := fmt.Fprintln(w, "No presets. Save one with `suki preset add <name> --provider <provider>`.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "NAME\tPROVIDER\tMODEL\tEFFORT\tPERSONALITY\tDESCRIPTION")
				for _, p := range presets {
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\n", p.Name, p.Provider, orDefault(p.Model), orDefault(p.Effort), orDefault(p.Personality), p.Description)
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "show <name>", short: "Show a preset", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "preset.show", result: newPreset,
			params: func(args []string) (any, error) { return map[string]string{"name": args[0]}, nil },
			print: func(w io.Writer, r any) error {
				p := r.(*store.Preset)
				_, err := fmt.Fprintf(w, "Name:         %s\nProvider:     %s\nModel:        %s\nEffort:       %s\nPersonality:  %s\nDescription:  %s\n",
					p.Name, p.Provider, orDefault(p.Model), orDefault(p.Effort), orDefault(p.Personality), p.Description)
				return err
			},
		}.build(version),
		command{
			use: "rm <name>", short: "Remove a preset", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "preset.remove", result: newPreset,
			params: func(args []string) (any, error) { return map[string]string{"name": args[0]}, nil },
			print:  printLine("Removed preset %s", func(r any) []any { return []any{r.(*store.Preset).Name} }),
		}.build(version),
		presetApplyCommand(version),
		presetExportCommand(version),
		presetImportCommand(version),
	)
	return preset
}

func orDefault(s string) string {
	if s == "" {
		return "default"
	}
	return s
}

func presetApplyCommand(version string) *cobra.Command {
	var task int64
	return command{
		use: "apply <name> <task-id>", short: "Use a preset's settings for a task's next turns", args: cobra.ExactArgs(2),
		timeout: quickTimeout, method: "preset.apply", result: newPreset,
		params: func(args []string) (any, error) {
			id, err := parseID("task", args[1])
			task = id
			return map[string]any{"name": args[0], "task": id}, err
		},
		print: printLine("Task %d uses preset %s from its next turn", func(r any) []any { return []any{task, r.(*store.Preset).Name} }),
	}.build(version)
}

func presetExportCommand(version string) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "export [names...]",
		Short: "Write presets, all by default, as versioned JSON",
		RunE: func(cmd *cobra.Command, args []string) error {
			var file supervisor.PresetFile
			if err := callSupervisor(cmd, version, quickTimeout, "preset.export", map[string]any{"names": args}, &file); err != nil {
				return err
			}
			if output == "" {
				return writeJSON(cmd.OutOrStdout(), file)
			}
			var b bytes.Buffer
			if err := writeJSON(&b, file); err != nil {
				return err
			}
			if err := os.WriteFile(output, b.Bytes(), 0o644); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "Exported %d preset(s) to %s\n", len(file.Presets), output)
			return err
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "Write to this file instead of standard output")
	return cmd
}

func presetImportCommand(version string) *cobra.Command {
	var replace, asJSON bool
	cmd := &cobra.Command{
		Use:   "import <file|->",
		Short: "Add the presets in a file (- reads standard input); all or none",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := cmd.InOrStdin()
			if args[0] != "-" {
				f, err := os.Open(args[0])
				if err != nil {
					return err
				}
				defer f.Close()
				in = f
			}
			data, err := io.ReadAll(io.LimitReader(in, maxPresetFile+1))
			if err != nil {
				return err
			}
			if len(data) > maxPresetFile {
				return fmt.Errorf("%s is larger than %d bytes", args[0], maxPresetFile)
			}
			var presets []store.Preset
			if err := callSupervisor(cmd, version, quickTimeout, "preset.import", map[string]any{"data": string(data), "replace": replace}, &presets); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), presets)
			}
			names := make([]string, len(presets))
			for i, p := range presets {
				names[i] = p.Name
			}
			if len(names) == 0 {
				names = []string{"none"}
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Imported %d preset(s): %s\n", len(presets), strings.Join(names, ", "))
			return err
		},
	}
	cmd.Flags().BoolVar(&replace, "replace", false, "Overwrite presets with the same names")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write the imported presets as JSON")
	return cmd
}
