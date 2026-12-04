package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/git"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git.Run(context.Background(), dir, git.DefaultTimeout, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// newGitHubRepo is a repository whose origin, https://github.com/acme/widget.git,
// is really a local bare repository (through url.insteadOf), with main pushed.
func newGitHubRepo(t *testing.T) (repo, bare string) {
	t.Helper()
	repo = newRepo(t, "")
	bare = filepath.ToSlash(filepath.Join(t.TempDir(), "origin.git"))
	gitIn(t, repo, "init", "-q", "--bare", bare)
	gitIn(t, repo, "remote", "add", "origin", "https://github.com/acme/widget.git")
	gitIn(t, repo, "config", "url."+bare+".insteadOf", "https://github.com/acme/widget.git")
	gitIn(t, repo, "push", "-q", "origin", "main")
	return repo, bare
}

// startedTask registers repo and starts a task in it.
func startedTask(t *testing.T, dir, repo string) TaskView {
	t.Helper()
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix login"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	return task
}

func TestCommitPreviewsAndRefusesEmptyCommits(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	task := startedTask(t, dir, newRepo(t, ""))
	wt := task.Workspace.Path

	err := call(t, dir, "git.commit", commitParams{Task: task.ID, Message: "nothing", All: true}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "nothing to commit") {
		t.Fatalf("empty commit: %v", err)
	}
	if err := call(t, dir, "git.commit", commitParams{Task: task.ID, Message: "  "}, nil); errCode(err) != "bad_request" {
		t.Fatalf("blank message: %v", err)
	}

	must(t, os.WriteFile(filepath.Join(wt, "login.go"), []byte("package login\n"), 0o600))
	var st BranchStatus
	must(t, call(t, dir, "git.status", taskParams{Task: task.ID}, &st))
	if st.Branch != task.Workspace.Branch || st.TaskBranch != st.Branch || len(st.Untracked) != 1 || len(st.Staged) != 0 {
		t.Fatalf("status: %+v", st)
	}
	err = call(t, dir, "git.commit", commitParams{Task: task.ID, Message: "add login"}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("commit with nothing staged: %v", err)
	}

	var c CommitResult
	must(t, call(t, dir, "git.commit", commitParams{Task: task.ID, Message: "add login", All: true}, &c))
	if len(c.Files) != 1 || c.Files[0].Path != "login.go" || c.Files[0].Status != "?" || len(c.Commit) != 40 {
		t.Fatalf("commit: %+v", c)
	}
	if got := gitIn(t, wt, "log", "-1", "--format=%s"); got != "add login" {
		t.Fatalf("HEAD subject = %q", got)
	}

	// A worktree moved off its branch is refused.
	gitIn(t, wt, "checkout", "-q", "--detach")
	must(t, os.WriteFile(filepath.Join(wt, "more.go"), []byte("package login\n"), 0o600))
	err = call(t, dir, "git.commit", commitParams{Task: task.ID, Message: "more", All: true}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "detached") {
		t.Fatalf("commit on a detached HEAD: %v", err)
	}
}

func TestBranchActionsWaitForTheAgentTurn(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	task := startedTask(t, dir, newRepo(t, ""))
	must(t, os.WriteFile(filepath.Join(task.Workspace.Path, "a.txt"), []byte("a\n"), 0o600))
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "wait"}, nil))
	for _, tc := range []struct {
		method string
		params any
	}{
		{"git.commit", commitParams{Task: task.ID, Message: "x", All: true}},
		{"git.push", pushParams{Task: task.ID}},
		{"git.update", updateParams{Task: task.ID}},
	} {
		err := call(t, dir, tc.method, tc.params, nil)
		if errCode(err) != "conflict" || !strings.Contains(err.Error(), "running turn") {
			t.Errorf("%s during a turn: %v", tc.method, err)
		}
	}
	must(t, call(t, dir, "turn.stop", taskParams{Task: task.ID}, nil))
}

func TestPushShowsThePlanAndForcesOnlyWithALease(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo, bare := newGitHubRepo(t)
	task := startedTask(t, dir, repo)
	wt, branch := task.Workspace.Path, task.Workspace.Branch
	must(t, os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a\n"), 0o600))
	must(t, call(t, dir, "git.commit", commitParams{Task: task.ID, Message: "first", All: true}, nil))

	var plan PushPlan
	must(t, call(t, dir, "git.push", pushParams{Task: task.ID, DryRun: true}, &plan))
	if plan.Remote != "origin" || plan.Branch != branch || plan.RemoteHead != "" || plan.Ahead != 1 || plan.Pushed ||
		len(plan.Commits) != 1 || plan.Commits[0].Subject != "first" {
		t.Fatalf("dry run: %+v", plan)
	}
	if _, err := git.Run(context.Background(), bare, git.DefaultTimeout, "rev-parse", "--verify", "refs/heads/"+branch); err == nil {
		t.Fatal("a dry run pushed")
	}
	if err := call(t, dir, "git.push", pushParams{Task: task.ID, ExpectHead: strings.Repeat("0", 40)}, nil); errCode(err) != "conflict" {
		t.Fatalf("push after the branch moved: %v", err)
	}
	if err := call(t, dir, "git.push", pushParams{Task: task.ID, Remote: "--upload-pack=x"}, nil); errCode(err) != "not_found" {
		t.Fatalf("unknown remote: %v", err)
	}
	must(t, call(t, dir, "git.push", pushParams{Task: task.ID, ExpectHead: plan.Head}, &plan))
	if !plan.Pushed || gitIn(t, bare, "rev-parse", "refs/heads/"+branch) != plan.Head {
		t.Fatalf("push: %+v", plan)
	}
	if err := call(t, dir, "git.push", pushParams{Task: task.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("pushing an up-to-date branch: %v", err)
	}

	// Rewrite the pushed commit: the remote is now "ahead" of the branch.
	gitIn(t, wt, "commit", "-q", "--amend", "-m", "first, reworded")
	must(t, call(t, dir, "git.push", pushParams{Task: task.ID, DryRun: true}, &plan))
	if plan.Ahead != 1 || plan.Behind != 1 {
		t.Fatalf("diverged plan: %+v", plan)
	}
	err := call(t, dir, "git.push", pushParams{Task: task.ID}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "git merge origin/"+branch) {
		t.Fatalf("diverged push without force: %v", err)
	}
	must(t, call(t, dir, "git.push", pushParams{Task: task.ID, Force: true}, &plan))
	if !plan.Pushed || !plan.Force || gitIn(t, bare, "rev-parse", "refs/heads/"+branch) != plan.Head {
		t.Fatalf("forced push: %+v", plan)
	}
}

func TestUpdateMergesTheBaseAndAbortsOnConflict(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	task := startedTask(t, dir, repo) // from HEAD, so its base is main
	wt := task.Workspace.Path
	commitIn := func(dir, name, content, message string) {
		t.Helper()
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
		gitIn(t, dir, "add", name)
		gitIn(t, dir, "commit", "-q", "-m", message)
	}

	var r UpdateResult
	must(t, call(t, dir, "git.update", updateParams{Task: task.ID}, &r))
	if r.Base != "main" || r.Result != "up_to_date" {
		t.Fatalf("update with nothing new: %+v", r)
	}
	commitIn(repo, "main.txt", "main\n", "on main")
	must(t, call(t, dir, "git.update", updateParams{Task: task.ID}, &r))
	if r.Result != "fast_forward" || r.After != gitIn(t, repo, "rev-parse", "main") {
		t.Fatalf("fast-forward: %+v", r)
	}
	commitIn(wt, "task.txt", "task\n", "on task")
	commitIn(repo, "main2.txt", "main\n", "more on main")
	must(t, call(t, dir, "git.update", updateParams{Task: task.ID}, &r))
	if r.Result != "merged" || gitIn(t, wt, "rev-list", "--count", "--merges", "HEAD") != "1" {
		t.Fatalf("merge: %+v", r)
	}

	// Uncommitted changes are never merged over.
	must(t, os.WriteFile(filepath.Join(wt, "task.txt"), []byte("edited\n"), 0o600))
	if err := call(t, dir, "git.update", updateParams{Task: task.ID}, nil); errCode(err) != "dirty" {
		t.Fatalf("update of a dirty worktree: %v", err)
	}
	gitIn(t, wt, "checkout", "--", "task.txt")

	// A conflict is reported with its files and the merge is undone.
	commitIn(wt, "shared.txt", "task version\n", "task side")
	commitIn(repo, "shared.txt", "main version\n", "main side")
	before := gitIn(t, wt, "rev-parse", "HEAD")
	err := call(t, dir, "git.update", updateParams{Task: task.ID}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "shared.txt") || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("conflicting update: %v", err)
	}
	var st BranchStatus
	must(t, call(t, dir, "git.status", taskParams{Task: task.ID}, &st))
	if st.Head != before || st.Operation != "" || !st.Clean() {
		t.Fatalf("after the conflict: %+v", st)
	}

	if err := call(t, dir, "git.update", updateParams{Task: task.ID, Base: "no-such-branch"}, nil); errCode(err) != "not_found" {
		t.Fatalf("unknown base: %v", err)
	}
}

func TestUpdateNeedsABaseForATaskStartedFromACommit(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID, Base: gitIn(t, repo, "rev-parse", "HEAD")}, &task))
	err := call(t, dir, "git.update", updateParams{Task: task.ID}, nil)
	if errCode(err) != "bad_request" || !strings.Contains(err.Error(), "--base") {
		t.Fatalf("update without a recorded base: %v", err)
	}
	must(t, call(t, dir, "git.update", updateParams{Task: task.ID, Base: "main"}, nil))
}

func TestPushSendsABranchMovedOntoCommitsPushedElsewhere(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo, bare := newGitHubRepo(t)
	task := startedTask(t, dir, repo)
	wt, branch := task.Workspace.Path, task.Workspace.Branch
	var plan PushPlan
	must(t, call(t, dir, "git.push", pushParams{Task: task.ID}, &plan))

	// main moves on and is pushed; the task branch fast-forwards onto it, so
	// it has no commit that origin lacks, yet origin's copy of it is behind.
	must(t, os.WriteFile(filepath.Join(repo, "next.txt"), []byte("next\n"), 0o600))
	gitIn(t, repo, "add", "next.txt")
	gitIn(t, repo, "commit", "-q", "-m", "next")
	gitIn(t, repo, "push", "-q", "origin", "main")
	gitIn(t, wt, "merge", "-q", "--ff-only", "main")

	plan = PushPlan{}
	must(t, call(t, dir, "git.push", pushParams{Task: task.ID}, &plan))
	if !plan.Pushed {
		t.Fatalf("push: %+v", plan)
	}
	if got, want := gitIn(t, bare, "rev-parse", "refs/heads/"+branch), gitIn(t, wt, "rev-parse", "HEAD"); got != want {
		t.Fatalf("origin's %s = %s, want %s", branch, got, want)
	}
}

// Hooks inside a task worktree that differ from the checkout's are refused
// with their own code; a start says it ran none of the branch's hooks.
func TestChangedWorktreeHooksAreRefused(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	gitIn(t, repo, "config", "core.autocrlf", "false")
	must(t, os.MkdirAll(filepath.Join(repo, ".githooks"), 0o755))
	commitFile(t, repo, filepath.Join(".githooks", "pre-commit"), "#!/bin/sh\nexit 0\n", "hooks")
	gitIn(t, repo, "config", "core.hooksPath", ".githooks")
	project := addProject(t, dir, repo)
	task := newTaskIn(t, dir, project, "Fix")
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if !strings.Contains(task.Notice, ".githooks") {
		t.Fatalf("start notice %q", task.Notice)
	}
	must(t, os.WriteFile(filepath.Join(task.Workspace.Path, ".githooks", "pre-commit"), []byte("#!/bin/sh\necho changed\n"), 0o755))
	err := call(t, dir, "git.commit", commitParams{Task: task.ID, Message: "x", All: true}, nil)
	if errCode(err) != "hooks_changed" || !strings.Contains(err.Error(), ".githooks/pre-commit") {
		t.Fatalf("commit with a changed hook: %v", err)
	}
}
