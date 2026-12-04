package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/supervisor"
)

func TestDiffShowsWorktreeChanges(t *testing.T) {
	activeTask(t)
	out, _, err := execute("diff", "1")
	if err != nil || !strings.HasPrefix(out, "No changes on narby/1-fix-login since ") {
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
	if err != nil || !strings.Contains(out, " fix.go | +1 -0\n") || !strings.Contains(out, "1 file changed, +1 -0 on narby/1-fix-login") {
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

	// Added lines that look like headers are still added lines.
	b.Reset()
	patch := "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n+++ b/evil\n--- a/fake\n" +
		"diff --git a/y b/y\nBinary files a/y and b/y differ\n"
	if err := printPatch(&b, patch, false, true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\x1b[32m+++ b/evil\x1b[0m\n", "\x1b[31m--- a/fake\x1b[0m\n", "\x1b[1m+++ b/x\x1b[0m\n", "\x1b[1mBinary files a/y and b/y differ\x1b[0m\n"} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("lacks %q:\n%q", want, b.String())
		}
	}
}

func TestDiffSelectsACommitOrUncommittedChanges(t *testing.T) {
	activeTask(t)
	show, _, err := execute("task", "show", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var task supervisor.TaskView
	if err := json.Unmarshal([]byte(show), &task); err != nil {
		t.Fatal(err)
	}
	wt := task.Workspace.Path
	if err := os.WriteFile(filepath.Join(wt, "fix.go"), []byte("package fix\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "fix.go"}, {"-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "-m", "fix"}} {
		if out, err := exec.Command("git", append([]string{"-C", wt}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	out, _, err := execute("diff", "1", "--worktree")
	if err != nil || !strings.HasPrefix(out, "No changes uncommitted on narby/1-fix-login since ") {
		t.Fatalf("worktree: %v %q", err, out)
	}
	out, _, err = execute("diff", "1", "--commit", "HEAD", "--stat")
	if err != nil || !strings.Contains(out, " fix.go | +1 -0\n") || !strings.Contains(out, "1 file changed, +1 -0 in commit ") {
		t.Fatalf("commit: %v %q", err, out)
	}
	out, _, err = execute("diff", "1", "--range", "HEAD..HEAD")
	if err != nil || !strings.HasPrefix(out, "No changes from ") {
		t.Fatalf("range: %v %q", err, out)
	}
	if _, _, err := execute("diff", "1", "--commit", "HEAD", "--worktree"); err == nil {
		t.Fatal("accepted --commit with --worktree")
	}
	if _, _, err := execute("diff", "1", "--commit", "nope"); err == nil || !strings.Contains(err.Error(), "no commit named nope") {
		t.Fatalf("missing commit: %v", err)
	}
}
