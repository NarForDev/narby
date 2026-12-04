package supervisor

import (
	"slices"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/github/ghtest"
	"github.com/NarForDev/narby/internal/store"
)

func TestMergeRefusesOpenTodosAndAsksGitHubWithoutAdmin(t *testing.T) {
	dir := stateDir(t)
	serveConfig(t, dir, Config{})
	repo, _ := newGitHubRepo(t)
	task := startedTask(t, dir, repo)
	branch := task.Workspace.Branch
	head := gitIn(t, repo, "rev-parse", branch)
	pull := func(state string) map[string]any {
		return map[string]any{"number": 5, "url": "https://github.com/acme/widget/pull/5", "state": state, "isDraft": false,
			"mergeable": "MERGEABLE", "mergeStateStatus": "CLEAN", "reviewDecision": "APPROVED",
			"headRefName": branch, "headRefOid": head, "baseRefName": "main",
			"headRepositoryOwner": map[string]string{"login": "acme"}}
	}
	script := func(state string, merge ghtest.Response) []ghtest.Response {
		return []ghtest.Response{ghtest.SignedIn("octo"),
			ghtest.JSON(t, []any{pull(state)}, "pr", "list"),
			ghtest.JSON(t, pull(state), "pr", "view", "5"),
			ghtest.JSON(t, []map[string]any{{"name": "test", "bucket": "pass", "state": "SUCCESS"}}, "pr", "checks", "5"),
			merge,
		}
	}
	merged := ghtest.Response{Args: []string{"pr", "merge"}}
	fake := ghtest.Install(t, script("OPEN", merged)...)

	var todo store.Todo
	must(t, call(t, dir, "todo.add", todoAddParams{Task: task.ID, Text: "update the changelog"}, &todo))
	must(t, call(t, dir, "todo.add", todoAddParams{Task: task.ID, Text: "maybe later", NonBlocking: true}, nil))
	if err := call(t, dir, "todo.add", todoAddParams{Task: task.ID, Text: "two\nlines"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("a multi-line todo: %v", err)
	}

	var plan MergePlan
	must(t, call(t, dir, "github.merge", mergeParams{Task: task.ID, DryRun: true}, &plan))
	if plan.PR.Number != 5 || plan.PR.ReviewDecision != "APPROVED" || plan.CI.State != "pass" || len(plan.Todos) != 1 ||
		len(plan.Refusals) != 1 || !strings.Contains(plan.Refusals[0], "blocking todo") {
		t.Fatalf("preview: %+v", plan)
	}
	err := call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "squash", ExpectHead: head}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "blocking todo") {
		t.Fatalf("merge with an open todo: %v", err)
	}
	merges := func() [][]string {
		var out [][]string
		for _, args := range fake.Calls(t) {
			if len(args) > 1 && args[1] == "merge" {
				out = append(out, args)
			}
		}
		return out
	}
	if len(merges()) != 0 {
		t.Fatal("gh was asked to merge despite an open todo")
	}

	must(t, call(t, dir, "todo.done", todoParams{Task: task.ID, ID: todo.ID}, nil))
	if err := call(t, dir, "github.merge", mergeParams{Task: task.ID}, nil); errCode(err) != "bad_request" {
		t.Fatalf("merge without a method: %v", err)
	}
	if err := call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "--admin"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("an unknown method: %v", err)
	}
	err = call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "squash", ExpectHead: strings.Repeat("0", 40)}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "moved") {
		t.Fatalf("merge after the head moved: %v", err)
	}
	err = call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "squash", ExpectHead: head, ExpectNumber: 4}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "not #4 as previewed") {
		t.Fatalf("merge of another pull request than previewed: %v", err)
	}
	err = call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "squash", ExpectHead: head, ExpectNumber: 5, ExpectBase: "release"}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "not release as previewed") {
		t.Fatalf("merge after the base changed: %v", err)
	}
	must(t, call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "squash", Auto: true, DeleteBranch: true, ExpectHead: head, ExpectNumber: 5, ExpectBase: "main"}, &plan))
	if !plan.Requested {
		t.Fatalf("merge: %+v", plan)
	}
	want := []string{"pr", "merge", "5", "--squash", "--match-head-commit", head, "--auto", "--delete-branch", "--repo", "acme/widget"}
	if got := merges(); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Fatalf("gh merge calls = %v, want %v", got, want)
	}

	// GitHub's refusal (branch protection, permissions) is reported as given.
	fake.Script(t, script("OPEN", ghtest.Response{Args: []string{"pr", "merge"}, Exit: 1,
		Stderr: "X Pull request acme/widget#5 is not mergeable: the base branch policy prohibits the merge.\n"})...)
	err = call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "merge"}, nil)
	if errCode(err) != "github" || !strings.Contains(err.Error(), "base branch policy prohibits the merge") {
		t.Fatalf("a refused merge: %v", err)
	}

	// Narby does not ask to merge a pull request that is not open.
	fake.Script(t, script("MERGED", merged)...)
	err = call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "merge"}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "merged") {
		t.Fatalf("merging a merged pull request: %v", err)
	}
	// A fork's pull request from a branch of the same name is never merged.
	fork := pull("OPEN")
	fork["isCrossRepository"], fork["headRepositoryOwner"] = true, map[string]string{"login": "mallory"}
	fake.Script(t, ghtest.SignedIn("octo"), ghtest.JSON(t, []any{fork}, "pr", "list"), ghtest.JSON(t, fork, "pr", "view", "5"), merged)
	err = call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "merge"}, nil)
	if code := errCode(err); code != "not_found" && code != "conflict" {
		t.Fatalf("merging a fork's pull request: %v", err)
	}
	fork["isCrossRepository"] = false // even if the listing says otherwise, the owner must match
	fake.Script(t, ghtest.SignedIn("octo"), ghtest.JSON(t, []any{pull("OPEN")}, "pr", "list"), ghtest.JSON(t, fork, "pr", "view", "5"), merged)
	err = call(t, dir, "github.merge", mergeParams{Task: task.ID, Method: "merge"}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "mallory") {
		t.Fatalf("merging another owner's head: %v", err)
	}

	for _, args := range fake.Calls(t) {
		if slices.Contains(args, "--admin") {
			t.Errorf("gh got --admin: %v", args)
		}
	}
	if n := len(merges()); n != 2 { // the accepted and the refused one; the log is kept across scripts
		t.Fatalf("gh merge calls: %d, want 2", n)
	}
}

func TestTodosListAndRemove(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	task := startedTask(t, dir, newRepo(t, ""))
	var todo store.Todo
	must(t, call(t, dir, "todo.add", todoAddParams{Task: task.ID, Text: "  write docs "}, &todo))
	if todo.Text != "write docs" || !todo.Blocking {
		t.Fatalf("todo: %+v", todo)
	}
	if err := call(t, dir, "todo.done", todoParams{Task: task.ID + 1, ID: todo.ID}, nil); errCode(err) != "not_found" {
		t.Fatalf("another task's todo: %v", err)
	}
	must(t, call(t, dir, "todo.rm", todoParams{Task: task.ID, ID: todo.ID}, nil))
	var todos []store.Todo
	must(t, call(t, dir, "todo.list", taskParams{Task: task.ID}, &todos))
	if len(todos) != 0 {
		t.Fatalf("todos after removal: %+v", todos)
	}
	if err := call(t, dir, "todo.list", taskParams{Task: 999}, nil); errCode(err) != "not_found" {
		t.Fatalf("todos of a missing task: %v", err)
	}
}
