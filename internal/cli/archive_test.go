package cli

import (
	"strings"
	"testing"
)

func TestArchiveAndRestoreCommands(t *testing.T) {
	activeTask(t)
	out, _, err := execute("task", "archive", "1")
	if err != nil || out != "Archived task 1. Its worktree is kept; remove it with `narby workspace remove 1`.\n" {
		t.Fatalf("archive: %v %q", err, out)
	}
	if out, _, _ := execute("task", "list"); strings.Contains(out, "Fix login") {
		t.Fatalf("list shows an archived task:\n%s", out)
	}
	if out, _, _ := execute("task", "list", "--archived"); !strings.Contains(out, "Fix login") || !strings.Contains(out, "ready") {
		t.Fatalf("list --archived:\n%s", out)
	}
	if out, _, _ := execute("task", "show", "1"); !strings.Contains(out, "\nArchived:  ") {
		t.Fatalf("show:\n%s", out)
	}
	if _, _, err := execute("task", "archive", "1"); err == nil || !strings.Contains(err.Error(), "already archived") {
		t.Fatalf("archive twice: %v", err)
	}
	if out, _, err := execute("task", "restore", "1"); err != nil || out != "Restored task 1\n" {
		t.Fatalf("restore: %v %q", err, out)
	}
	if out, _, _ := execute("task", "list"); !strings.Contains(out, "Fix login") {
		t.Fatalf("list after restore:\n%s", out)
	}
}
