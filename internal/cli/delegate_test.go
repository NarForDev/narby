package cli

import (
	"strings"
	"testing"
)

func TestDelegateCommands(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("delegate", "list", "1"); err != nil || out != "Task 1: delegation off\nNo delegated tasks.\n" {
		t.Fatalf("list: %v %q", err, out)
	}
	if out, _, err := execute("delegate", "on", "1"); err != nil || !strings.HasPrefix(out, "Task 1 may delegate.") {
		t.Fatalf("on: %v %q", err, out)
	}
	if out, _, err := execute("delegate", "list", "1"); err != nil || !strings.HasPrefix(out, "Task 1: delegation on\n") {
		t.Fatalf("list after on: %v %q", err, out)
	}
	if out, _, err := execute("delegate", "off", "1"); err != nil || !strings.HasPrefix(out, "Task 1 no longer delegates") {
		t.Fatalf("off: %v %q", err, out)
	}
	if _, _, err := execute("delegate", "on", "9"); ExitCode(err) != 4 {
		t.Fatalf("unknown task: %v", err)
	}
}
