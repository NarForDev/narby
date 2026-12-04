package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/github/ghtest"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
)

func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func shownTask(t *testing.T) supervisor.TaskView {
	t.Helper()
	out, _, err := execute("task", "show", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var task supervisor.TaskView
	if err := json.Unmarshal([]byte(out), &task); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestCommitPushAndUpdateCommands(t *testing.T) {
	activeTask(t)
	task := shownTask(t)
	bare := filepath.ToSlash(filepath.Join(t.TempDir(), "origin.git"))
	gitCmd(t, task.ProjectRoot, "init", "-q", "--bare", bare)
	gitCmd(t, task.ProjectRoot, "remote", "add", "origin", bare)
	gitCmd(t, task.ProjectRoot, "config", "user.email", "t@example.com")
	gitCmd(t, task.ProjectRoot, "config", "user.name", "T")
	gitCmd(t, task.ProjectRoot, "push", "-q", "origin", "main")
	if err := os.WriteFile(filepath.Join(task.Workspace.Path, "login.go"), []byte("package login\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err := execute("commit", "1")
	if err != nil || !strings.Contains(out, "Untracked:\n  ? login.go\n") || !strings.Contains(out, "Commit with:") {
		t.Fatalf("preview: %v %q", err, out)
	}
	if out, _, err := execute("commit", "1", "-m", "add login"); ExitCode(err) != ExitConflict || out != "" {
		t.Fatalf("commit with nothing staged: %v %q", err, out)
	}
	out, _, err = execute("commit", "1", "-m", "add login", "--all")
	if err != nil || !strings.Contains(out, "Committed ") || !strings.Contains(out, "1 file(s)") {
		t.Fatalf("commit: %v %q", err, out)
	}

	out, _, err = execute("push", "1", "--dry-run")
	if err != nil || !strings.Contains(out, "is a new branch on origin") || !strings.Contains(out, "1 commit(s) to push") ||
		!strings.Contains(out, "add login") || strings.Contains(out, "Pushed") {
		t.Fatalf("dry run: %v %q", err, out)
	}
	out, _, err = execute("push", "1")
	if err != nil || !strings.Contains(out, "Pushed narby/1-fix-login to origin") {
		t.Fatalf("push: %v %q", err, out)
	}

	out, _, err = execute("update", "1")
	if err != nil || !strings.Contains(out, "already has everything in main") {
		t.Fatalf("update: %v %q", err, out)
	}
}

func TestTaskTitlesAreCleanedAndForksAnnounced(t *testing.T) {
	task := &supervisor.TaskView{Task: store.Task{ID: 3, Title: "Fix\x1b]52;c;cm0gLXJmIH4=\x07 it"},
		Source: &store.TaskSource{Kind: "pr", Number: 5, Title: "Fix it", FromFork: true}}
	var b strings.Builder
	if err := printTask(&b, task); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.Contains(out, "\x1b") || !strings.Contains(out, "Task 3: Fix it\n") || !strings.Contains(out, "code in a fork") {
		t.Fatalf("task show: %q", out)
	}
}

func TestUnwatchSaysWhetherTheRepositoryWasPolled(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("github", "unwatch", "1"); err != nil || out != "The repository was not being polled.\n" {
		t.Fatalf("unwatch: %v %q", err, out)
	}
}

func TestCIIsUnknownWhenGhIsSignedOut(t *testing.T) {
	activeTask(t, fakeGH(ghtest.Install(t, ghtest.SignedOut())))
	task := shownTask(t)
	gitCmd(t, task.ProjectRoot, "remote", "add", "origin", "https://github.com/acme/widget.git")
	out, _, err := execute("ci", "1")
	if err != nil || !strings.Contains(out, ": unknown\n") || !strings.Contains(out, "gh auth login") {
		t.Fatalf("ci: %v %q", err, out)
	}
	out, _, err = execute("github", "status", "--repo", "1")
	if err != nil || !strings.Contains(out, "gh:         installed at") || !strings.Contains(out, "Signed in:  no") ||
		!strings.Contains(out, "acme/widget") {
		t.Fatalf("github status: %v %q", err, out)
	}
}
