package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/supervisor"
)

// TestCommentsAndAgentReview drives comments and an agent review through
// the CLI against the fake Codex.
func TestCommentsAndAgentReview(t *testing.T) {
	activeTask(t)
	show, _, err := execute("task", "show", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var task supervisor.TaskView
	if err := json.Unmarshal([]byte(show), &task); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(task.Workspace.Path, "a.go"), []byte("package a\n\nfunc A() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err := execute("comment", "add", "1", "--file", "a.go", "--line", "1-3", "Name", "this", "better")
	if err != nil || !strings.HasPrefix(out, "Added comment 1 on a.go lines 1-3, worktree on ") {
		t.Fatalf("add: %v %q", err, out)
	}
	if out, err := executeWithInput("from stdin\n", "comment", "add", "1", "--file", "a.go", "--line", "3", "-"); err != nil || !strings.Contains(out, "Added comment 2 on a.go line 3") {
		t.Fatalf("add from stdin: %v %q", err, out)
	}
	for _, line := range []string{"0", "3-2", "x"} {
		if _, _, err := execute("comment", "add", "1", "--file", "a.go", "--line", line, "x"); err == nil || ExitCode(err) != 2 {
			t.Errorf("--line %s: %v", line, err)
		}
	}
	if err := os.WriteFile(filepath.Join(task.Workspace.Path, "a.go"), []byte("package a\n\nfunc B() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute("comment", "list", "1")
	if err != nil || !strings.Contains(out, "1   a.go  1-3    worktree on ") || !strings.Contains(out, "unsent, outdated  Name this better") ||
		!strings.Contains(out, "from stdin") {
		t.Fatalf("list: %v %q", err, out)
	}
	out, _, err = execute("comment", "send", "1")
	if err != nil || !strings.HasPrefix(out, "Sent 2 comments to the agent in turn 1.") {
		t.Fatalf("send: %v %q", err, out)
	}
	if out, _, err := execute("comment", "list", "1", "--pending"); err != nil || !strings.HasPrefix(out, "No comments.") {
		t.Fatalf("pending after send: %v %q", err, out)
	}

	// Wait for the comments' turn to end; a review cannot start during it.
	if _, _, err := execute("chat", "1"); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute("review", "agent", "1")
	if err != nil || !strings.HasPrefix(out, "Reviewing task 1's changes from ") || !strings.Contains(out, ": completed\n") ||
		strings.Contains(out, "Stale") {
		t.Fatalf("review agent: %v %q", err, out)
	}
	out, _, err = execute("review", "agents", "1")
	if err != nil || !strings.Contains(out, "1   completed  codex") || !strings.Contains(out, "+worktree") {
		t.Fatalf("review agents: %v %q", err, out)
	}
	if err := os.WriteFile(filepath.Join(task.Workspace.Path, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute("review", "findings", "1")
	if err != nil || !strings.HasPrefix(out, "Review 1 by codex of ") || !strings.Contains(out, "Stale: the worktree has changed since this snapshot.") {
		t.Fatalf("review findings: %v %q", err, out)
	}
}
