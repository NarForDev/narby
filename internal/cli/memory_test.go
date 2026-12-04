package cli

import (
	"strings"
	"testing"
)

func TestMemoryCommands(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("memory", "list", "1"); err != nil || !strings.HasPrefix(out, "No notes.") {
		t.Fatalf("empty list: %v %q", err, out)
	}
	if out, _, err := execute("memory", "add", "1", "Reports use decimal, never float"); err != nil || out != "Kept note 1.\n" {
		t.Fatalf("add: %v %q", err, out)
	}
	out, _, err := execute("memory", "list", "1", "DECIMAL")
	if err != nil || !strings.Contains(out, "1   user") || !strings.Contains(out, "Reports use decimal") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if out, _, err := execute("memory", "list", "1", "zzz"); err != nil || out != "No notes contain \"zzz\".\n" {
		t.Fatalf("no match: %v %q", err, out)
	}
	if _, _, err := execute("memory", "forget", "1", "9"); ExitCode(err) != 4 {
		t.Fatalf("forget unknown: %v", err)
	}
	if out, _, err := execute("memory", "forget", "1", "1"); err != nil || out != "Forgot note 1.\n" {
		t.Fatalf("forget: %v %q", err, out)
	}
	if _, _, err := execute("memory", "add", "x", "note"); ExitCode(err) != 2 {
		t.Fatalf("bad repo id: %v", err)
	}
}
