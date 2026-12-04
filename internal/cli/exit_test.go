package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

func TestExitCodeClassifiesErrors(t *testing.T) {
	for err, want := range map[error]int{
		nil:                                                     ExitOK,
		errors.New("disk full"):                                 ExitError,
		usage(errors.New("bad flag")):                           ExitUsage,
		ipc.Errorf("bad_request", "x"):                          ExitUsage,
		ipc.Errorf("conflict", "x"):                             ExitConflict,
		ipc.Errorf("dirty", "x"):                                ExitConflict,
		ipc.Errorf("ignored_files", "x"):                        ExitConflict,
		ipc.Errorf("busy", "x"):                                 ExitConflict,
		ipc.Errorf("untrusted", "x"):                            ExitConflict,
		ipc.Errorf("hooks_changed", "x"):                        ExitConflict,
		ipc.Errorf("unsupported", "x"):                          ExitError,
		ipc.Errorf("unavailable", "x"):                          ExitError,
		ipc.Errorf("not_found", "x"):                            ExitNotFound,
		ipc.Errorf("git", "x"):                                  ExitError,
		fmt.Errorf("wrapped: %w", ipc.Errorf("not_found", "x")): ExitNotFound,
	} {
		if got := ExitCode(err); got != want {
			t.Errorf("ExitCode(%v) = %d, want %d", err, got, want)
		}
	}
}

func TestCommandsExitWithDocumentedCodes(t *testing.T) {
	activeTask(t)
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"task", "show", "1"}, ExitOK},
		{[]string{"bogus"}, ExitUsage},
		{[]string{"task", "bogus"}, ExitUsage},
		{[]string{"task", "show"}, ExitUsage},
		{[]string{"task", "show", "1", "--no-such-flag"}, ExitUsage},
		{[]string{"task", "show", "abc"}, ExitUsage},
		{[]string{"chat", "1", "--detach"}, ExitUsage},
		{[]string{"search", "x", "--since", "soon"}, ExitUsage},
		// cobra's own required-flag and flag-group checks
		{[]string{"diff", "1", "--commit", "HEAD", "--worktree"}, ExitUsage},
		{[]string{"comment", "add", "1", "--file", "fix.go", "x"}, ExitUsage},
		{[]string{"preset", "add", "nop"}, ExitUsage},
		{[]string{"task", "edit", "1", "--priority", "bogus"}, ExitUsage},
		{[]string{"task", "edit", "1"}, ExitUsage},
		{[]string{"commit", "1", "--all"}, ExitUsage},
		{[]string{"chat", "1", "   "}, ExitUsage},
		{[]string{"chat", "1", "x", "--json", "--partial", "--detach"}, ExitUsage},
		{[]string{"chat", "1", "x", "--json", "--partial", "--queue"}, ExitUsage},
		{[]string{"task", "show", "99"}, ExitNotFound},
		{[]string{"approve", "99"}, ExitNotFound},
		{[]string{"task", "start", "1"}, ExitConflict},
		{[]string{"chat", "1", "fail please"}, ExitError},
		{[]string{"chat", "1", "fail again", "--json"}, ExitError},
	} {
		_, _, err := execute(c.args...)
		if got := ExitCode(err); got != c.want {
			t.Errorf("narby %s: exit %d (%v), want %d", strings.Join(c.args, " "), got, err, c.want)
		}
	}
}

// Commands without --json, and why. Every other command must offer it.
var withoutJSON = map[string]string{
	"narby export":          "--format json or ndjson",
	"narby preset export":   "always writes JSON",
	"narby supervisor run":  "runs in the foreground until stopped",
	"narby supervisor stop": "its only result is the exit code",
	"narby version":         "plain text is the contract",
}

func TestEveryCommandOffersJSON(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if !c.HasSubCommands() && c.Flags().Lookup("json") == nil {
			if _, ok := withoutJSON[c.CommandPath()]; !ok {
				t.Errorf("%s has no --json flag; add one, or list it in withoutJSON with the reason", c.CommandPath())
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(NewCommand("test-version"))
}

func TestStreamingCommandsWriteNDJSON(t *testing.T) {
	activeTask(t)
	for _, name := range []string{"one", "two"} {
		if _, _, err := execute("check", "add", "1", name, "--", "git", "status"); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := execute("check", "run", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		var run store.CheckRun
		if err := json.Unmarshal(scanner.Bytes(), &run); err != nil {
			t.Fatalf("not one JSON value per line: %q\n%s", scanner.Text(), out)
		}
		names = append(names, run.CheckName)
	}
	if strings.Join(names, ",") != "one,two" {
		t.Fatalf("runs: %v\n%s", names, out)
	}
}
