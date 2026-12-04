package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
)

func TestCheckCommands(t *testing.T) {
	activeTask(t)
	if _, _, err := execute("check", "add", "1", "status", "git", "status"); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("add without --: %v", err)
	}
	out, _, err := execute("check", "add", "1", "status", "--timeout", "2m", "--", "git", "status", "--short")
	if err != nil || out != "Added check 1 (status): git status --short\n" {
		t.Fatalf("add: %v %q", err, out)
	}
	if _, _, err := execute("check", "add", "1", "lint", "--", "git", "no such command"); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute("check", "list", "1")
	if err != nil || !strings.Contains(out, `lint    10m0s    git "no such command"`) || !strings.Contains(out, "status  2m0s") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if out, _, _ := execute("check", "results", "1"); !strings.Contains(out, "lint    not run") {
		t.Fatalf("results before a run:\n%s", out)
	}

	out, _, err = execute("check", "run", "1")
	if err == nil || err.Error() != "1 of 2 checks did not pass" {
		t.Fatalf("run: %v", err)
	}
	for _, want := range []string{"Running every check in task 1's worktree…\n", "✗ lint failed (exit 1) in ", "  │ git: 'no such command' is not a git command", "✓ status passed in "} {
		if !strings.Contains(out, want) {
			t.Fatalf("run output lacks %q:\n%s", want, out)
		}
	}
	out, _, err = execute("check", "run", "1", "nosuch")
	if ExitCode(err) != ExitNotFound || strings.Contains(out, "Running") {
		t.Fatalf("run of an unknown check: %v %q", err, out)
	}
	out, _, err = execute("check", "run", "1", "status", "--json")
	var run store.CheckRun
	if err != nil || json.Unmarshal([]byte(out), &run) != nil || run.CheckName != "status" || run.State != "passed" {
		t.Fatalf("run --json: %v %q", err, out)
	}

	show, _, _ := execute("task", "show", "1", "--json")
	var task supervisor.TaskView
	if err := json.Unmarshal([]byte(show), &task); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(task.Workspace.Path, "x.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute("check", "results", "1")
	if err != nil || !strings.Contains(out, "failed (exit 1) (stale: the worktree changed since)") || !strings.Contains(out, "passed (stale") {
		t.Fatalf("results:\n%s", out)
	}
	if out, _, err := execute("check", "remove", "2"); err != nil || out != "Removed check 2 (lint)\n" {
		t.Fatalf("remove: %v %q", err, out)
	}
}

func TestPrintRunShowsTheEndOfFailedOutput(t *testing.T) {
	var lines []string
	for i := range 30 {
		lines = append(lines, "line "+string(rune('a'+i%26)))
	}
	code := 2
	var b strings.Builder
	if err := printRun(&b, store.CheckRun{TaskID: 4, CheckName: "test", State: "failed", ExitCode: &code, Output: strings.Join(lines, "\n") + "\x1b[2J\n", DurationMS: 1500}); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	if !strings.HasPrefix(got, "✗ test failed (exit 2) in 1.5s\n  │ … 10 earlier lines; see `narby check results 4 --json`\n") ||
		strings.Count(got, "  │ line") != 20 || strings.Contains(got, "\x1b") {
		t.Fatalf("got:\n%s", got)
	}
}
