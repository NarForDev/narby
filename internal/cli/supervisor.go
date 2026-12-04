package cli

import (
	"context"
	"errors"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
)

// callSupervisor calls method on the supervisor, starting it, or replacing an
// idle one from another build, as needed.
func callSupervisor(cmd *cobra.Command, version string, timeout time.Duration, method string, params, out any) error {
	dir, err := supervisor.DefaultDir()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
	defer cancel()
	client, err := supervisor.Connect(ctx, dir, version, func() error { return supervisor.Launch(dir) })
	if err != nil {
		return err
	}
	defer client.Close()
	return client.Call(ctx, method, params, out)
}

func statusCommand(version string) *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use: "status", Short: "Show local supervisor health, starting it if needed", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var st supervisor.Status
			if err := callSupervisor(cmd, version, 30*time.Second, "status", nil, &st); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), st)
			}
			lastCrash := "none recorded"
			if st.LastCrash != nil {
				lastCrash = st.LastCrash.Local().Format(time.DateTime)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintf(w, "Supervisor\trunning (pid %d, version %s, protocol %d)\n", st.PID, st.Version, st.Protocol)
			fmt.Fprintf(w, "Uptime\t%s\n", time.Duration(st.UptimeSeconds)*time.Second)
			fmt.Fprintf(w, "State\t%s\n", st.StateDir)
			fmt.Fprintf(w, "Goroutines\t%d\n", st.Goroutines)
			fmt.Fprintf(w, "Heap\t%.1f MiB\n", float64(st.HeapBytes)/(1<<20))
			fmt.Fprintf(w, "Last crash\t%s\n", lastCrash)
			fmt.Fprintf(w, "Operations\t%d in progress\n", st.Operations)
			return w.Flush()
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return command
}

func supervisorCommand(version string) *cobra.Command {
	command := &cobra.Command{Use: "supervisor", Short: "Run or stop the local supervisor", Args: cobra.NoArgs}
	command.AddCommand(&cobra.Command{
		Use: "run", Short: "Run the supervisor in the foreground", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := supervisor.DefaultDir()
			if err != nil {
				return err
			}
			err = supervisor.Run(cmd.Context(), supervisor.Config{Dir: dir, Version: version, IdleTimeout: supervisor.IdleTimeout})
			if errors.Is(err, supervisor.ErrAlreadyRunning) {
				_, err = fmt.Fprintln(cmd.ErrOrStderr(), "narby: supervisor already running")
			}
			return err
		},
	})
	var force bool
	stop := &cobra.Command{
		Use: "stop", Short: "Stop the running supervisor", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := supervisor.DefaultDir()
			if err != nil {
				return err
			}
			switch err := supervisor.Stop(cmd.Context(), dir, force); {
			case errors.Is(err, supervisor.ErrNotRunning):
				_, err = fmt.Fprintln(cmd.OutOrStdout(), "supervisor is not running")
				return err
			case err != nil:
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "supervisor stopped")
			return err
		},
	}
	stop.Flags().BoolVar(&force, "force", false, "Kill an unresponsive supervisor")
	command.AddCommand(stop)
	return command
}
