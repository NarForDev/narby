package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/supervisor"
)

func TestReviewMarkAndStatus(t *testing.T) {
	activeTask(t)
	out, _, err := execute("review", "status", "1")
	if err != nil || !strings.HasPrefix(out, "No changes on narby/1-fix-login since ") {
		t.Fatalf("clean: %v %q", err, out)
	}
	show, _, err := execute("task", "show", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var task supervisor.TaskView
	if err := json.Unmarshal([]byte(show), &task); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(task.Workspace.Path, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "package a\n")
	write("b.go", "package b\n")

	out, _, err = execute("review", "mark", "1", "a.go")
	if err != nil || !strings.Contains(out, "✓ a.go  reviewed\n") || !strings.Contains(out, "· b.go  unreviewed\n") ||
		!strings.HasSuffix(out, "1 of 2 changed files reviewed on narby/1-fix-login\n") {
		t.Fatalf("mark: %v %q", err, out)
	}
	write("a.go", "package a // edited\n")
	out, _, err = execute("review", "status", "1")
	if err != nil || !strings.Contains(out, "! a.go  changed since review\n") || !strings.HasSuffix(out, "0 of 2 changed files reviewed on narby/1-fix-login\n") {
		t.Fatalf("status after edit: %v %q", err, out)
	}
	if _, _, err := execute("review", "mark", "1", "c.go"); err == nil || !strings.Contains(err.Error(), `did not change "c.go"`) {
		t.Fatalf("mark an unchanged file: %v", err)
	}
}
