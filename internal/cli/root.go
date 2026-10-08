package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/roadmap"
	"github.com/NarForDev/suki/internal/runtimecheck"
	"github.com/NarForDev/suki/internal/tui"
)

func NewCommand(version string) *cobra.Command {
	root := &cobra.Command{
		Use:           "suki",
		Short:         "A local-first coding-agent workspace (foundation build)",
		Long:          "Suki is a Go CLI/TUI foundation for personal coding agents.\nCodex agents run in task worktrees with `suki chat`; sign-in goes through Codex itself.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !isTerminal(cmd.InOrStdin()) || !isTerminal(cmd.OutOrStdout()) {
				return cmd.Help()
			}
			return tui.Run(cmd.Context(), version, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	root.Version = version
	root.SetVersionTemplate("suki {{.Version}}\n")
	root.AddCommand(&cobra.Command{
		Use: "version", Short: "Print the build version", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "suki", version)
			return err
		},
	})
	root.AddCommand(&cobra.Command{
		Use: "ui", Short: "Open the interactive foundation and roadmap", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !isTerminal(cmd.InOrStdin()) || !isTerminal(cmd.OutOrStdout()) {
				return errors.New("ui requires an interactive terminal; use doctor or roadmap --json for scripts")
			}
			return tui.Run(cmd.Context(), version, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	})
	root.AddCommand(doctorCommand(), roadmapCommand(), statusCommand(version), supervisorCommand(version),
		repoCommand(version), taskCommand(version), workspaceCommand(version), codexCommand(version), chatCommand(version), diffCommand(version), checkCommand(version))
	root.AddCommand(turnCommands(version)...)
	return root
}

func isTerminal(stream any) bool {
	file, ok := stream.(*os.File)
	return ok && term.IsTerminal(file.Fd())
}

func doctorCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use: "doctor", Short: "Inspect executable availability without running providers", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			report := struct {
				Authentication string               `json:"authentication"`
				Connectivity   string               `json:"connectivity"`
				Checks         []runtimecheck.Check `json:"checks"`
			}{"not_checked", "not_checked", runtimecheck.Inspect()}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), report)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			if _, err := fmt.Fprintln(w, "RUNTIME\tINSTALLED\tPATH"); err != nil {
				return err
			}
			for _, check := range report.Checks {
				if _, err := fmt.Fprintf(w, "%s\t%t\t%s\n", check.Name, check.Installed, check.Path); err != nil {
					return err
				}
			}
			if err := w.Flush(); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "\nAvailability only. Authentication and server connectivity were not checked.")
			return err
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return command
}

func roadmapCommand() *cobra.Command {
	var asJSON bool
	var query string
	command := &cobra.Command{
		Use: "roadmap", Short: "Inspect the 74 planned product features", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			features, err := roadmap.Search(query)
			if err != nil {
				return fmt.Errorf("read roadmap: %w", err)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), features)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			if _, err := fmt.Fprintln(w, "ID\tSTATUS\tFEATURE\tDELIVERY"); err != nil {
				return err
			}
			for _, feature := range features {
				if _, err := fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", feature.ID, feature.Status, feature.Name, feature.Delivery); err != nil {
					return err
				}
			}
			return w.Flush()
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	command.Flags().StringVar(&query, "query", "", "Search feature names and implementation notes")
	return command
}

func writeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
