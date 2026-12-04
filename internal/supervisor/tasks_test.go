package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/workspace"
)

// newRepo creates a repository with one commit, optionally with a
// post-checkout hook that sleeps so a checkout takes a known time.
func newRepo(t *testing.T, hookDelay string) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"commit", "-q", "--allow-empty", "-m", "initial"},
	} {
		if _, err := git.Run(context.Background(), repo, git.DefaultTimeout, args...); err != nil {
			t.Fatal(err)
		}
	}
	if hookDelay != "" {
		hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
		if err := os.WriteFile(hook, []byte("#!/bin/sh\nsleep "+hookDelay+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func call(t *testing.T, dir, method string, params, out any) error {
	t.Helper()
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return client.Call(ctx, method, params, out)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func errCode(err error) string {
	var ipcErr *ipc.Error
	if errors.As(err, &ipcErr) {
		return ipcErr.Code
	}
	return ""
}

func TestTaskLifecycleOverIPC(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	sub := filepath.Join(repo, "pkg")
	must(t, os.Mkdir(sub, 0o700))

	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: sub}, &project))
	realRepo, err := filepath.EvalSymlinks(repo) // the root is stored resolved, as git reports it
	must(t, err)
	if !strings.EqualFold(project.Root, realRepo) {
		t.Fatalf("root %q, want %q", project.Root, repo)
	}
	if err := call(t, dir, "project.add", projectAddParams{Path: repo}, nil); errCode(err) != "conflict" {
		t.Fatalf("duplicate repo: %v", err)
	}
	if err := call(t, dir, "project.add", projectAddParams{Path: "relative"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("relative path: %v", err)
	}

	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix: login/timeout!",
		Objective: "Login survives slow networks", Criteria: []string{"tests pass"}}, &task))
	if task.State != "backlog" || task.Slug != "fix-login-timeout" || task.Goal == nil || len(task.Goal.Criteria) != 1 {
		t.Fatalf("created: %+v", task)
	}

	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if task.State != "active" || task.Workspace == nil || task.Workspace.State != "ready" {
		t.Fatalf("started: %+v", task)
	}
	if err := call(t, dir, "project.add", projectAddParams{Path: task.Workspace.Path}, nil); errCode(err) != "bad_request" {
		t.Fatalf("imported a task worktree: %v", err)
	}
	if err := call(t, dir, "task.start", taskStartParams{ID: task.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("started twice: %v", err)
	}
	if err := call(t, dir, "project.remove", idParams{ID: project.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("removed repo with a live workspace: %v", err)
	}

	must(t, call(t, dir, "goal.progress", noteParams{ID: task.ID, Note: "reproduced"}, &task))
	var tasks []TaskView
	must(t, call(t, dir, "task.list", nil, &tasks))
	if len(tasks) != 1 || tasks[0].Workspace == nil || tasks[0].WorkspaceMissing {
		t.Fatalf("list: %+v", tasks)
	}

	must(t, call(t, dir, "workspace.remove", idParams{ID: task.ID}, &task))
	if task.State != "backlog" || task.Workspace.State != "removed" {
		t.Fatalf("after remove: %+v", task)
	}
	must(t, call(t, dir, "task.done", idParams{ID: task.ID}, &task))
	if err := call(t, dir, "task.show", idParams{ID: 99}, nil); errCode(err) != "not_found" {
		t.Fatalf("missing task: %v", err)
	}
}

func TestRepoListGoalAndRemoveOverIPC(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	kept, moved := newRepo(t, ""), newRepo(t, "")
	var a, b ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: kept}, &a))
	must(t, call(t, dir, "project.add", projectAddParams{Path: moved}, &b))
	must(t, os.Rename(moved, moved+"-moved")) // the user moved the repository away

	var projects []ProjectView
	must(t, call(t, dir, "project.list", nil, &projects))
	if len(projects) != 2 || projects[0].Missing || !projects[1].Missing {
		t.Fatalf("list: %+v", projects)
	}

	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: a.ID, Title: "Fix", Objective: "old", Criteria: []string{"old"}}, &task))
	must(t, call(t, dir, "goal.set", goalSetParams{ID: task.ID, Objective: " new ", Criteria: []string{"builds", " tests pass "}}, &task))
	if g := task.Goal; g == nil || g.Objective != "new" || len(g.Criteria) != 2 || g.Criteria[1].Text != "tests pass" {
		t.Fatalf("goal not replaced: %+v", task.Goal)
	}
	for name, p := range map[string]goalSetParams{
		"blank criterion":    {ID: task.ID, Criteria: []string{" "}},
		"oversize objective": {ID: task.ID, Objective: strings.Repeat("x", maxText+1)},
	} {
		if err := call(t, dir, "goal.set", p, nil); errCode(err) != "bad_request" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := call(t, dir, "goal.set", goalSetParams{ID: 99, Objective: "x"}, nil); errCode(err) != "not_found" {
		t.Fatalf("missing task: %v", err)
	}
	must(t, call(t, dir, "task.show", idParams{ID: task.ID}, &task))
	if task.Goal.Objective != "new" { // a rejected update changes nothing
		t.Fatalf("goal changed by a rejected update: %+v", task.Goal)
	}

	var removed map[string]int64
	must(t, call(t, dir, "project.remove", idParams{ID: a.ID}, &removed))
	if removed["deleted_tasks"] != 1 {
		t.Fatalf("remove: %v", removed)
	}
	if err := call(t, dir, "task.show", idParams{ID: task.ID}, nil); errCode(err) != "not_found" {
		t.Fatalf("task outlived its repo: %v", err)
	}
	must(t, call(t, dir, "project.remove", idParams{ID: b.ID}, nil)) // a missing repo can still be unregistered
	if err := call(t, dir, "project.remove", idParams{ID: b.ID}, nil); errCode(err) != "not_found" {
		t.Fatalf("removed twice: %v", err)
	}
	must(t, call(t, dir, "project.list", nil, &projects))
	if len(projects) != 0 {
		t.Fatalf("after remove: %+v", projects)
	}
}

func TestIdleExitWaitsForOperationInProgress(t *testing.T) {
	dir := stateDir(t)
	repo := newRepo(t, "1") // checkout takes about a second; created first, as setup outlasts the idle timeout
	r := start(dir, 100*time.Millisecond)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "slow"}, &task))

	// Start the task, then disconnect long before the checkout finishes.
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	_ = client.Call(ctx, "task.start", taskStartParams{ID: task.ID}, nil)
	cancel()
	client.Close()

	select {
	case err := <-r.done:
		t.Fatalf("supervisor exited mid-operation: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	must(t, r.exit(t)) // exits once the checkout is done and it is idle again

	startServing(t, dir)
	var shown TaskView
	must(t, call(t, dir, "task.show", idParams{ID: task.ID}, &shown))
	if shown.State != "active" || shown.Workspace == nil || shown.Workspace.State != "ready" {
		t.Fatalf("operation did not complete: %+v", shown)
	}
}

func TestConnectReplacesIdleSupervisorFromAnotherBuild(t *testing.T) {
	dir := stateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	old := make(chan error, 1)
	go func() { old <- Run(ctx, Config{Dir: dir, Version: "old"}) }()
	for {
		if client, err := dial(context.Background(), dir); err == nil {
			client.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	var replacement *running
	client, err := Connect(context.Background(), dir, "test", func() error { replacement = start(dir, 0); return nil })
	must(t, err)
	defer func() { client.Close(); replacement.cancel(); <-replacement.done }()
	if client.ServerVersion != "test" {
		t.Fatalf("connected to %q", client.ServerVersion)
	}
	select {
	case err := <-old:
		must(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("old supervisor kept running")
	}
}

func TestSlugify(t *testing.T) {
	for title, want := range map[string]string{
		"Fix: login/timeout!":   "fix-login-timeout",
		"  ../../etc/passwd  ":  "etc-passwd",
		"日本語":                   "task",
		strings.Repeat("a", 60): strings.Repeat("a", 40),
	} {
		if got := slugify(title); got != want {
			t.Errorf("slugify(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestReplacementWaitsWhileAnotherClientIsConnected(t *testing.T) {
	dir := stateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	old := make(chan error, 1)
	go func() { old <- Run(ctx, Config{Dir: dir, Version: "old"}) }()
	defer func() { cancel(); <-old }()
	var other *ipc.Client
	for {
		var err error
		if other, err = dial(context.Background(), dir); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer other.Close()

	_, err := Connect(context.Background(), dir, "test", func() error { t.Fatal("launched a replacement"); return nil })
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("replacement not refused: %v", err)
	}
	if other.Call(context.Background(), "status", nil, nil) != nil {
		t.Fatal("old supervisor stopped while a client was connected")
	}
}

func TestStartupReconcilesInBackground(t *testing.T) {
	dir := stateDir(t)
	repo := newRepo(t, "")
	// A previous supervisor crashed after git created the worktree.
	db, err := store.Open(filepath.Join(dir, "narby.db"))
	must(t, err)
	p, err := db.AddProject("repo", repo, time.Now())
	must(t, err)
	id, err := db.CreateTask(p.ID, "Fix", "fix", store.Goal{}, time.Now())
	must(t, err)
	head, err := git.ResolveCommit(context.Background(), repo, "HEAD")
	must(t, err)
	wt, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	path := filepath.Join(wt, "1")
	_, err = db.InsertWorkspace(id, path, "narby/1-fix", head, time.Now())
	must(t, err)
	must(t, git.AddWorktree(context.Background(), repo, path, "narby/1-fix", head))
	db.Close()

	startServing(t, dir)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var task TaskView
		must(t, call(t, dir, "task.show", idParams{ID: id}, &task))
		if task.Workspace != nil && task.Workspace.State == "ready" && task.State == "active" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("not reconciled: %+v", task)
		}
	}
}

func TestTaskDiffOverIPC(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	if err := call(t, dir, "task.diff", diffParams{ID: task.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("diff before start: %v", err)
	}
	if err := call(t, dir, "task.diff", diffParams{ID: 99}, nil); errCode(err) != "not_found" {
		t.Fatalf("diff of an unknown task: %v", err)
	}
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	must(t, os.WriteFile(filepath.Join(task.Workspace.Path, "notes.md"), []byte("# Plan\n"), 0o600))

	var d TaskDiff
	must(t, call(t, dir, "task.diff", diffParams{ID: task.ID}, &d))
	if d.Base != task.Workspace.BaseCommit || d.Branch != task.Workspace.Branch || len(d.Files) != 1 ||
		d.Files[0].Path != "notes.md" || !strings.Contains(d.Patch, "+# Plan") {
		t.Fatalf("diff: %+v", d)
	}
	d = TaskDiff{}
	must(t, call(t, dir, "task.diff", diffParams{ID: task.ID, Stat: true}, &d))
	if len(d.Files) != 1 || d.Patch != "" {
		t.Fatalf("stat: %+v", d)
	}
}

func TestFindProjectOverIPC(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	sub := filepath.Join(repo, "pkg")
	must(t, os.MkdirAll(sub, 0o700))
	var found FoundProject
	must(t, call(t, dir, "project.find", projectAddParams{Path: sub}, &found))
	real, err := filepath.EvalSymlinks(repo) // as the supervisor resolves it (macOS /private, Windows short names)
	must(t, err)
	if found.Project != nil || !workspace.SamePath(found.Root, real) {
		t.Fatalf("unregistered: %+v", found)
	}
	var added ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &added))
	must(t, call(t, dir, "project.find", projectAddParams{Path: sub}, &found))
	if found.Project == nil || found.Project.ID != added.ID {
		t.Fatalf("registered: %+v", found)
	}
	if err := call(t, dir, "project.find", projectAddParams{Path: t.TempDir()}, nil); errCode(err) != "bad_request" {
		t.Fatalf("not a repository: %v", err)
	}
}
