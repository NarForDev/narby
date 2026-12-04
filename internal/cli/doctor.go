package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/runtimecheck"
	"github.com/NarForDev/narby/internal/supervisor"
)

// doctorReport is `narby doctor --json`.
type doctorReport struct {
	Authentication string               `json:"authentication"`
	Connectivity   string               `json:"connectivity"`
	Checks         []runtimecheck.Check `json:"checks"`
	// Supervisor is null when none is running or it could not report;
	// SupervisorError says which.
	Supervisor      *supervisor.Diagnostics `json:"supervisor"`
	SupervisorError string                  `json:"supervisor_error,omitempty"`
}

func doctorCommand() *cobra.Command {
	var asJSON bool
	var export string
	command := &cobra.Command{
		Use:   "doctor",
		Short: "Inspect runtimes and the local supervisor without starting either",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			report := doctorReport{Authentication: "not_checked", Connectivity: "not_checked", Checks: runtimecheck.Inspect()}
			logPath := "" // no state directory: no log to export
			if dir, err := supervisor.DefaultDir(); err != nil {
				report.SupervisorError = err.Error()
			} else {
				report.Supervisor, report.SupervisorError = diagnose(cmd.Context(), dir)
				logPath = supervisor.LogPath(dir)
			}
			if export != "" {
				if err := writeExport(export, report, logPath); err != nil {
					return fmt.Errorf("export diagnostics: %w", err)
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s with secrets redacted. Read it before sharing: redaction cannot recognise every secret.\n", export)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), report)
			}
			return printDoctor(cmd.OutOrStdout(), report)
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	command.Flags().StringVar(&export, "export", "", "Also write the report and supervisor log, secrets redacted, to this new .zip file")
	return command
}

// diagnose asks a running supervisor for diagnostics. It never starts one:
// doctor must not change what it inspects.
func diagnose(ctx context.Context, dir string) (*supervisor.Diagnostics, string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// An empty directory is made private when a supervisor starts in it.
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		if err := supervisor.CheckStateDir(dir); err != nil {
			return nil, fmt.Sprintf("cannot be used: %v", err)
		}
	}
	client, err := supervisor.Dial(ctx, dir)
	if err != nil {
		var rejected *ipc.Error
		if errors.As(err, &rejected) {
			return nil, fmt.Sprintf("a supervisor is running but refused this build: %v", err)
		}
		return nil, "not running"
	}
	defer client.Close()
	var d supervisor.Diagnostics
	if err := client.Call(ctx, "diagnostics", nil, &d); err != nil {
		return nil, fmt.Sprintf("supervisor %s did not report diagnostics: %v", client.ServerVersion, err)
	}
	return &d, ""
}

func printDoctor(out io.Writer, r doctorReport) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "RUNTIME\tINSTALLED\tPATH")
	for _, check := range r.Checks {
		fmt.Fprintf(w, "%s\t%t\t%s\n", check.Name, check.Installed, check.Path)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out, "\nAvailability only. Authentication and server connectivity were not checked.")
	fmt.Fprintln(out)
	d := r.Supervisor
	if d == nil {
		_, err := fmt.Fprintf(out, "Supervisor: %s\n", r.SupervisorError)
		return err
	}
	st := d.Supervisor
	w = tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "Supervisor\tpid %d, version %s, up %s\n", st.PID, st.Version, time.Duration(st.UptimeSeconds)*time.Second)
	fmt.Fprintf(w, "Database\tschema %d of %d\n", d.SchemaVersion, d.SchemaLatest)
	fmt.Fprintf(w, "Running turns\t%d\n", len(d.RunningTurns))
	for _, t := range d.RunningTurns {
		fmt.Fprintf(w, "\ttask %d, turn %d (%s), since %s\n", t.TaskID, t.TurnID, t.Provider, t.StartedAt.Local().Format(time.DateTime))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if d.ProcessError != "" {
		_, err := fmt.Fprintf(out, "Processes: unavailable (%s)\n", d.ProcessError)
		return err
	}
	fmt.Fprintln(out, "\nProcesses (supervisor first; CPU is total time used):")
	w = tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PID\tPARENT\tCPU\tMEMORY\tNAME")
	for _, p := range d.Processes {
		fmt.Fprintf(w, "%d\t%d\t%s\t%.1f MiB\t%s\n", p.PID, p.PPID, p.CPU.Round(10*time.Millisecond), float64(p.Memory)/(1<<20), p.Name)
	}
	return w.Flush()
}
