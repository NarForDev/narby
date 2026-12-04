package cli

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/ipc"
)

// Exit codes. Scripts depend on them; docs/automation.md documents them.
const (
	ExitOK       = 0
	ExitError    = 1 // anything not listed below
	ExitUsage    = 2 // invalid command, arguments or flags
	ExitConflict = 3 // valid, but the current state does not allow it
	ExitNotFound = 4 // no such repository, task, check, approval, ...
)

// ExitCode is the process exit code for an error returned by a command.
func ExitCode(err error) int {
	var bad usageError
	var ipcErr *ipc.Error
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &bad):
		return ExitUsage
	case errors.As(err, &ipcErr):
		switch ipcErr.Code {
		case "bad_request":
			return ExitUsage
		case "conflict", "dirty", "ignored_files", "busy", "untrusted", "hooks_changed":
			return ExitConflict
		case "not_found":
			return ExitNotFound
		}
	}
	return ExitError
}

// usageError is a mistake in how a command was invoked.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// usage marks err, if any, as a usage error.
func usage(err error) error {
	if err == nil {
		return nil
	}
	return usageError{err}
}

// markUsageErrors makes cobra's argument and flag errors in c and its
// subcommands usage errors.
func markUsageErrors(c *cobra.Command) {
	c.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usage(err) })
	if c.HasSubCommands() && !c.Runnable() {
		// Cobra validates no arguments of a group without a run function, so
		// `narby task bogus` would print help and succeed.
		c.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	}
	if args := c.Args; args != nil {
		c.Args = func(cmd *cobra.Command, a []string) error { return usage(args(cmd, a)) }
	}
	// Cobra checks required flags and flag groups after PreRunE, returning
	// plain errors; checking them here first makes them usage errors.
	preRunE, preRun := c.PreRunE, c.PreRun
	c.PreRunE = func(cmd *cobra.Command, a []string) error {
		if err := cmd.ValidateRequiredFlags(); err != nil {
			return usage(err)
		}
		if err := cmd.ValidateFlagGroups(); err != nil {
			return usage(err)
		}
		if preRunE != nil {
			return preRunE(cmd, a)
		}
		if preRun != nil {
			preRun(cmd, a)
		}
		return nil
	}
	for _, sub := range c.Commands() {
		markUsageErrors(sub)
	}
}

// writeEvent writes one compact JSON value per line (NDJSON), for commands
// that report a sequence of results.
func writeEvent(w io.Writer, value any) error {
	return json.NewEncoder(w).Encode(value)
}
