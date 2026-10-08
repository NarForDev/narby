package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/suki/internal/supervisor"
)

func TestDiffShowsWorktreeChanges(t *testing.T) {
	activeTask(t)
	out, _, err := execute("diff", "1")
	if err != nil || !strings.HasPrefix(out, "No changes on suki/1-fix-login since ") {
		t.Fatalf("clean diff: %v %q", err, out)
	}
	show, _, err := execute("task", "show", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var task supervisor.TaskView
	if err := json.Unmarshal([]byte(show), &task); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(task.Workspace.Path, "fix.go"), []byte("package fix\x1b[2J\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err = execute("diff", "1")
	if err != nil || !strings.Contains(out, "+++ b/fix.go") || !strings.Contains(out, "+package fix\n") || strings.Contains(out, "\x1b") {
		t.Fatalf("diff: %v %q", err, out)
	}
	out, _, err = execute("diff", "1", "--stat")
	if err != nil || !strings.Contains(out, " fix.go | +1 -0\n") || !strings.Contains(out, "1 file changed, +1 -0 on suki/1-fix-login") {
		t.Fatalf("stat: %v %q", err, out)
	}
}

func TestPrintPatchColorsAndNotesTruncation(t *testing.T) {
	var b strings.Builder
	if err := printPatch(&b, "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+new\n same\n", true, true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\x1b[1m--- a/x\x1b[0m\n", "\x1b[31m-old\x1b[0m\n", "\x1b[32m+new\x1b[0m\n", "\x1b[36m@@ -1 +1 @@\x1b[0m\n", "\n same\n", "too large"} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("lacks %q:\n%q", want, b.String())
		}
	}
}
