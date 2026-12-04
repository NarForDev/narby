package supervisor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/github/ghtest"
)

func commitFile(t *testing.T, dir, name, content, message string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	gitIn(t, dir, "add", name)
	gitIn(t, dir, "commit", "-q", "-m", message)
}

func newTaskIn(t *testing.T, dir string, project int64, title string) TaskView {
	t.Helper()
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project, Title: title}, &task))
	return task
}

func TestStackedTasksStartFromAndRestackOntoTheirParent(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	project := addProject(t, dir, repo)
	a := newTaskIn(t, dir, project, "Base API")
	must(t, call(t, dir, "task.start", taskStartParams{ID: a.ID}, &a))
	commitFile(t, a.Workspace.Path, "api.txt", "v1\n", "api v1")

	b := newTaskIn(t, dir, project, "Use API")
	c := newTaskIn(t, dir, project, "Polish")
	var view StackView
	must(t, call(t, dir, "stack.set", stackSetParams{Task: b.ID, Parent: a.ID}, &view))
	must(t, call(t, dir, "stack.set", stackSetParams{Task: c.ID, Parent: b.ID}, &view))
	if err := call(t, dir, "stack.set", stackSetParams{Task: a.ID, Parent: c.ID}, nil); errCode(err) != "conflict" || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("a cycle: %v", err)
	}
	if err := call(t, dir, "stack.set", stackSetParams{Task: a.ID, Parent: a.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("a task on itself: %v", err)
	}
	if err := call(t, dir, "task.start", taskStartParams{ID: c.ID}, nil); errCode(err) != "conflict" || !strings.Contains(err.Error(), "has not started") {
		t.Fatalf("starting on an unstarted parent: %v", err)
	}

	// A stacked task starts at its parent's branch.
	must(t, call(t, dir, "task.start", taskStartParams{ID: b.ID}, &b))
	if b.Workspace.BaseCommit != gitIn(t, repo, "rev-parse", a.Workspace.Branch) {
		t.Fatal("the stacked task did not start from its parent's branch")
	}
	must(t, call(t, dir, "task.start", taskStartParams{ID: c.ID}, &c))
	commitFile(t, b.Workspace.Path, "use.txt", "uses api\n", "use api")

	// The parent moves on: the stack shows who is behind.
	commitFile(t, a.Workspace.Path, "api.txt", "v2\n", "api v2")
	must(t, call(t, dir, "stack.show", taskParams{Task: c.ID}, &view))
	if len(view.Entries) != 3 || view.Entries[0].Task != a.ID || view.Entries[1].Behind != 1 || view.Entries[2].Depth != 2 || view.Entries[2].Behind != 1 {
		t.Fatalf("stack: %+v", view.Entries)
	}

	// narby update on a stacked task merges its parent.
	var u UpdateResult
	must(t, call(t, dir, "git.update", updateParams{Task: b.ID}, &u))
	if u.Base != a.Workspace.Branch || u.Result != "merged" {
		t.Fatalf("update of a stacked task: %+v", u)
	}

	// A restack from the root updates everything above it, parents first.
	commitFile(t, a.Workspace.Path, "api.txt", "v3\n", "api v3")
	var r RestackResult
	must(t, call(t, dir, "stack.restack", taskParams{Task: a.ID}, &r))
	if r.Stopped != nil || len(r.Updated) != 2 || r.Updated[0].Task != b.ID || r.Updated[1].Task != c.ID {
		t.Fatalf("restack: %+v", r)
	}
	if got, _ := os.ReadFile(filepath.Join(c.Workspace.Path, "api.txt")); strings.TrimSpace(string(got)) != "v3" {
		t.Fatalf("the top of the stack has api.txt %q", got)
	}

	// A conflict stops the restack there; tasks above it are not touched.
	commitFile(t, a.Workspace.Path, "use.txt", "parent's version\n", "conflicting")
	cHead := gitIn(t, c.Workspace.Path, "rev-parse", "HEAD")
	bHead := gitIn(t, b.Workspace.Path, "rev-parse", "HEAD")
	must(t, call(t, dir, "stack.restack", taskParams{Task: a.ID}, &r))
	if r.Stopped == nil || r.Stopped.Task != b.ID || !strings.Contains(r.Stopped.Reason, "use.txt") || len(r.Updated) != 0 {
		t.Fatalf("conflicting restack: %+v", r)
	}
	if gitIn(t, b.Workspace.Path, "rev-parse", "HEAD") != bHead || gitIn(t, c.Workspace.Path, "rev-parse", "HEAD") != cHead {
		t.Fatal("a stopped restack changed a branch")
	}
	if st := gitIn(t, b.Workspace.Path, "status", "--porcelain"); st != "" {
		t.Fatalf("the conflicting merge was left behind: %q", st)
	}

	// Unstacking returns the task to its recorded base.
	must(t, call(t, dir, "stack.set", stackSetParams{Task: c.ID}, &view))
	if len(view.Entries) != 1 || view.Entries[0].Task != c.ID {
		t.Fatalf("unstacked: %+v", view.Entries)
	}
}

func TestRetargetWaitsForTheParentToMergeAndOnlyEditsTheBase(t *testing.T) {
	dir := stateDir(t)
	serveConfig(t, dir, Config{})
	repo, _ := newGitHubRepo(t)
	project := addProject(t, dir, repo)
	parent := newTaskIn(t, dir, project, "Parent")
	must(t, call(t, dir, "task.start", taskStartParams{ID: parent.ID}, &parent))
	child := newTaskIn(t, dir, project, "Child")
	must(t, call(t, dir, "stack.set", stackSetParams{Task: child.ID, Parent: parent.ID}, nil))
	must(t, call(t, dir, "task.start", taskStartParams{ID: child.ID}, &child))

	pull := func(number int, state, head, base string) map[string]any {
		return map[string]any{"number": number, "state": state, "headRefName": head, "baseRefName": base,
			"url": "https://github.com/acme/widget/pull/1", "headRepositoryOwner": map[string]string{"login": "acme"}}
	}
	script := func(parentState string) []ghtest.Response {
		return []ghtest.Response{ghtest.SignedIn("octo"),
			ghtest.JSON(t, []any{pull(10, parentState, parent.Workspace.Branch, "main")}, "pr", "list", "--head", parent.Workspace.Branch),
			ghtest.JSON(t, []any{pull(11, "OPEN", child.Workspace.Branch, parent.Workspace.Branch)}, "pr", "list", "--head", child.Workspace.Branch),
			{Args: []string{"pr", "edit"}},
		}
	}
	fake := ghtest.Install(t, script("OPEN")...)
	err := call(t, dir, "stack.retarget", retargetParams{Task: child.ID, Confirm: true}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "only after it merges") {
		t.Fatalf("retarget before the parent merged: %v", err)
	}

	fake.Script(t, script("MERGED")...)
	var plan RetargetPlan
	must(t, call(t, dir, "stack.retarget", retargetParams{Task: child.ID}, &plan))
	if plan.PR != 11 || plan.PRBase != parent.Workspace.Branch || plan.NewBase != "main" || plan.Retargeted {
		t.Fatalf("preview: %+v", plan)
	}
	for _, args := range fake.Calls(t) {
		if slices.Contains(args, "edit") {
			t.Fatalf("a preview without confirm edited the pull request: %v", args)
		}
	}
	must(t, call(t, dir, "stack.retarget", retargetParams{Task: child.ID, Confirm: true}, &plan))
	if !plan.Retargeted || !plan.EditedPRBase {
		t.Fatalf("retarget: %+v", plan)
	}
	var edits [][]string
	for _, args := range fake.Calls(t) {
		if slices.Contains(args, "edit") {
			edits = append(edits, args)
		}
		if slices.ContainsFunc(args, func(a string) bool { return a == "merge" || a == "create" || a == "comment" || a == "--force" }) {
			t.Errorf("gh was asked to do more than edit the base: %v", args)
		}
	}
	want := []string{"pr", "edit", "11", "--base", "main", "--repo", "acme/widget"}
	if len(edits) != 1 || !slices.Equal(edits[0], want) {
		t.Fatalf("edits = %v, want one %v", edits, want)
	}
	var view StackView
	must(t, call(t, dir, "stack.show", taskParams{Task: child.ID}, &view))
	if len(view.Entries) != 1 {
		t.Fatalf("the child is still stacked: %+v", view.Entries)
	}
	var u UpdateResult
	must(t, call(t, dir, "git.update", updateParams{Task: child.ID}, &u))
	if u.Base != "origin/main" {
		t.Fatalf("after retargeting the child updates from %q", u.Base)
	}
}

// Unstacking a task that started from its parent makes it update from the
// base of the stack's root again, not from the former parent's branch.
func TestUnstackRestoresTheBase(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	project := addProject(t, dir, repo)
	a := newTaskIn(t, dir, project, "Base API")
	must(t, call(t, dir, "task.start", taskStartParams{ID: a.ID}, &a))
	b := newTaskIn(t, dir, project, "Use API")
	must(t, call(t, dir, "stack.set", stackSetParams{Task: b.ID, Parent: a.ID}, nil))
	must(t, call(t, dir, "task.start", taskStartParams{ID: b.ID}, &b))
	must(t, call(t, dir, "task.show", idParams{ID: b.ID}, &b))
	if b.Source == nil || b.Source.BaseRef != a.Workspace.Branch {
		t.Fatalf("stacked base: %+v", b.Source)
	}

	var view StackView
	must(t, call(t, dir, "stack.set", stackSetParams{Task: b.ID}, &view))
	if view.Base != "main" {
		t.Fatalf("unstack view: %+v", view)
	}
	must(t, call(t, dir, "task.show", idParams{ID: b.ID}, &b))
	if b.Source.BaseRef != "main" {
		t.Fatalf("base after unstack: %q", b.Source.BaseRef)
	}
	commitFile(t, a.Workspace.Path, "api.txt", "v1\n", "api v1")
	var u UpdateResult
	must(t, call(t, dir, "git.update", updateParams{Task: b.ID}, &u))
	if u.Base != "main" || u.Result != "up_to_date" {
		t.Fatalf("update after unstack: %+v", u)
	}
}
