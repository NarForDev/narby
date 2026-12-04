package cli

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/github/ghtest"
)

func TestTodoBlocksPRMergeAndMergeNeedsYes(t *testing.T) {
	fake := ghtest.Install(t)
	activeTask(t, fakeGH(fake))
	task := shownTask(t)
	gitCmd(t, task.ProjectRoot, "remote", "add", "origin", "https://github.com/acme/widget.git")
	rev, err := exec.Command("git", "-C", task.ProjectRoot, "rev-parse", task.Workspace.Branch).Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(rev))
	pull := map[string]any{"number": 5, "url": "https://github.com/acme/widget/pull/5", "state": "OPEN", "mergeable": "MERGEABLE",
		"mergeStateStatus": "BLOCKED", "reviewDecision": "REVIEW_REQUIRED", "headRefName": task.Workspace.Branch, "headRefOid": head, "baseRefName": "main",
		"headRepositoryOwner": map[string]string{"login": "acme"}}
	fake.Script(t, ghtest.SignedIn("octo"), ghtest.JSON(t, []any{pull}, "pr", "list"), ghtest.JSON(t, pull, "pr", "view", "5"),
		ghtest.Response{Args: []string{"pr", "checks"}, Exit: 1, Stderr: "no checks reported on the 'x' branch"},
		ghtest.Response{Args: []string{"pr", "merge"}})

	out, _, err := execute("todo", "add", "1", "update", "the", "changelog")
	if err != nil || !strings.Contains(out, "Added todo 1 on task 1: update the changelog") {
		t.Fatalf("todo add: %v %q", err, out)
	}
	out, _, err = execute("pr", "merge", "1", "--squash", "--yes")
	if ExitCode(err) != ExitConflict || !strings.Contains(out, "Review:    review required") || !strings.Contains(out, "Todos:     1 open") ||
		!strings.Contains(out, "Narby will not merge: 1 open blocking todo") {
		t.Fatalf("merge with an open todo: %v %q", err, out)
	}
	if _, _, err := execute("todo", "done", "1", "1"); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute("todo", "list", "1")
	if err != nil || !strings.Contains(out, "done") {
		t.Fatalf("todo list: %v %q", err, out)
	}
	out, _, err = execute("pr", "merge", "1", "--squash")
	if err != nil || !strings.Contains(out, "Merge with: narby pr merge 1") {
		t.Fatalf("preview: %v %q", err, out)
	}
	if _, _, err := execute("pr", "merge", "1", "--squash", "--rebase", "--yes"); ExitCode(err) != ExitUsage {
		t.Fatalf("two methods: %v", err)
	}
	for _, args := range fake.Calls(t) {
		if args[1] == "merge" {
			t.Fatalf("gh merged without --yes or with a todo open: %v", args)
		}
	}
	out, _, err = execute("pr", "merge", "1", "--squash", "--yes")
	if err != nil || !strings.Contains(out, "GitHub merged pull request #5 (squash)") {
		t.Fatalf("merge: %v %q", err, out)
	}
	want := []string{"pr", "merge", "5", "--squash", "--match-head-commit", head, "--repo", "acme/widget"}
	if calls := fake.Calls(t); !slices.Equal(calls[len(calls)-1], want) {
		t.Fatalf("last gh call %v, want %v", calls[len(calls)-1], want)
	}
}

func TestStackCommands(t *testing.T) {
	activeTask(t)
	for _, args := range [][]string{{"task", "new", "1", "Follow-up"}, {"task", "stack", "2", "--on", "1"}, {"task", "start", "2"}} {
		if _, _, err := execute(args...); err != nil {
			t.Fatalf("narby %v: %v", args, err)
		}
	}
	out, _, err := execute("stack", "show", "2")
	if err != nil || !strings.Contains(out, "  #1 Fix login") || !strings.Contains(out, "*   #2 Follow-up") {
		t.Fatalf("stack show: %v %q", err, out)
	}
	out, _, err = execute("stack", "restack", "1")
	if err != nil || !strings.Contains(out, "task 2: up to date from narby/1-fix-login") {
		t.Fatalf("restack: %v %q", err, out)
	}
	if _, _, err := execute("task", "stack", "2"); ExitCode(err) != ExitUsage {
		t.Fatalf("task stack without --on or --off: %v", err)
	}
}
