package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/store"
)

var ctx = context.Background()

type fixture struct {
	t     *testing.T
	store *store.Store
	m     *Manager
}

func setup(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "narby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m, err := New(st, filepath.Join(t.TempDir(), "wt"))
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, store: st, m: m}
}

func (f *fixture) gitRun(dir string, args ...string) string {
	f.t.Helper()
	out, err := git.Run(ctx, dir, git.DefaultTimeout, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// task creates a repository with one commit and a backlog task for it.
func (f *fixture) task(title string) store.Task {
	f.t.Helper()
	repo := f.t.TempDir()
	f.gitRun(repo, "init", "-q", "-b", "main")
	f.gitRun(repo, "config", "user.email", "test@example.com")
	f.gitRun(repo, "config", "user.name", "Test")
	f.gitRun(repo, "commit", "-q", "--allow-empty", "-m", "initial")
	p, err := f.store.AddProject("repo", repo, time.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	return f.newTask(p.ID, title)
}

func (f *fixture) newTask(projectID int64, title string) store.Task {
	f.t.Helper()
	id, err := f.store.CreateTask(projectID, title, "fix-login", store.Goal{}, time.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	task, err := f.store.Task(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return task
}

func (f *fixture) state(taskID int64) (string, string) {
	f.t.Helper()
	task, _ := f.store.Task(taskID)
	w, _, _ := f.store.LatestWorkspace(taskID)
	return task.State, w.State
}

func TestCreateChecksOutTaskBranchWithoutTouchingMainCheckout(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	head := f.gitRun(task.ProjectRoot, "rev-parse", "HEAD")
	w, err := f.m.Create(ctx, task, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if w.Branch != "narby/1-fix-login" || w.State != "ready" || !Within(w.Path, f.m.Root()) {
		t.Fatalf("workspace: %+v", w)
	}
	if got := f.gitRun(w.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "narby/1-fix-login\n" {
		t.Fatalf("worktree on %q", got)
	}
	if after := f.gitRun(task.ProjectRoot, "rev-parse", "HEAD"); after != head {
		t.Fatal("main checkout moved")
	}
	if status := f.gitRun(task.ProjectRoot, "status", "--porcelain"); status != "" {
		t.Fatalf("main checkout modified: %q", status)
	}
	if taskState, _ := f.state(task.ID); taskState != "active" {
		t.Fatalf("task %s", taskState)
	}
}

func TestCreateRefusesForeignBranchAndLeavesNothing(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	f.gitRun(task.ProjectRoot, "branch", "narby/1-fix-login")
	_, err := f.m.Create(ctx, task, "HEAD")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err=%v", err)
	}
	if _, ok, _ := f.store.LatestWorkspace(task.ID); ok {
		t.Fatal("workspace recorded despite conflict")
	}
	if entries, _ := os.ReadDir(f.m.Root()); len(entries) != 0 {
		t.Fatal("directory created despite conflict")
	}
}

func TestFailedCreateIsUndoneAndRecorded(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	_, err := f.m.Create(ctx, task, "no-such-ref")
	if err == nil {
		t.Fatal("created from a missing ref")
	}
	if taskState, _ := f.state(task.ID); taskState != "backlog" {
		t.Fatalf("task %s after failure", taskState)
	}
}

func TestRemoveRefusesDirtyThenKeepsBranchAndResumesIt(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	w, err := f.m.Create(ctx, task, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Path, "work.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Remove(ctx, task, false, nil); !errors.Is(err, ErrDirty) {
		t.Fatalf("dirty remove: %v", err)
	}
	f.gitRun(w.Path, "add", "work.txt")
	f.gitRun(w.Path, "commit", "-q", "-m", "work")
	committed := f.gitRun(w.Path, "rev-parse", "HEAD")
	if err := f.m.Remove(ctx, task, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.Path); !os.IsNotExist(err) {
		t.Fatal("worktree directory still present")
	}
	if taskState, wsState := f.state(task.ID); taskState != "backlog" || wsState != "removed" {
		t.Fatalf("task=%s workspace=%s", taskState, wsState)
	}
	again, err := f.m.Create(ctx, task, "HEAD")
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if got := f.gitRun(again.Path, "rev-parse", "HEAD"); got != committed {
		t.Fatal("restart did not resume the task's branch")
	}
}

func TestRemoveForgetsWorktreeDeletedByHand(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	w, err := f.m.Create(ctx, task, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(w.Path); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Remove(ctx, task, false, nil); err != nil {
		t.Fatal(err)
	}
	if list, _ := git.Worktrees(ctx, task.ProjectRoot); len(list) != 1 {
		t.Fatalf("stale worktree record kept: %+v", list)
	}
}

func TestReconcileFinishesCompletedCreate(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	// Simulate a crash after git finished but before the store was updated.
	path := filepath.Join(f.m.Root(), "1", "1")
	head := f.gitRun(task.ProjectRoot, "rev-parse", "HEAD")
	head = head[:len(head)-1]
	if _, err := f.store.InsertWorkspace(task.ID, path, "narby/1-fix-login", head, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := git.AddWorktree(ctx, task.ProjectRoot, path, "narby/1-fix-login", head); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if taskState, wsState := f.state(task.ID); taskState != "active" || wsState != "ready" {
		t.Fatalf("task=%s workspace=%s", taskState, wsState)
	}
	if err := f.m.Reconcile(ctx); err != nil { // idempotent
		t.Fatal(err)
	}
}

func TestReconcileUndoesPartialCreate(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	// Simulate a crash mid-checkout: intent recorded, directory half-written.
	path := filepath.Join(f.m.Root(), "1", "1")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.InsertWorkspace(task.ID, path, "narby/1-fix-login", "0000000000000000000000000000000000000000", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if taskState, wsState := f.state(task.ID); taskState != "backlog" || wsState != "failed" {
		t.Fatalf("task=%s workspace=%s", taskState, wsState)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("partial directory left behind")
	}
}

func TestReconcileReturnsDirtyRemovalToReady(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	w, err := f.m.Create(ctx, task, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after marking removal, then an edit before restart.
	if err := f.store.SetWorkspaceState(w.ID, "ready", "removing", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Path, "late.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Reconcile(ctx); err == nil {
		t.Fatal("dirty worktree removal reported as success")
	}
	if _, wsState := f.state(task.ID); wsState != "ready" {
		t.Fatalf("workspace %s", wsState)
	}
	if _, err := os.Stat(filepath.Join(w.Path, "late.txt")); err != nil {
		t.Fatal("user file lost")
	}
}

func TestSameRepositoryCreatesTakeTurns(t *testing.T) {
	f := setup(t)
	first := f.task("One")
	second := f.newTask(first.ProjectID, "Two")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, task := range []store.Task{first, second} {
		wg.Add(1)
		go func() { defer wg.Done(); _, errs[i] = f.m.Create(ctx, task, "HEAD") }()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("concurrent creates: %v", errs)
	}
	if list, _ := git.Worktrees(ctx, first.ProjectRoot); len(list) != 3 {
		t.Fatalf("worktrees: %+v", list)
	}
}

func TestRootIsResolvedSoGitPathsMatch(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	base := t.TempDir()
	root := filepath.Join(base, "link")
	if err := os.Symlink(base, root); err != nil {
		t.Chdir(base) // no symlink privilege: still cover a relative root
		root = "wt"
	}
	m, err := New(f.store, root)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(m.Root()) {
		t.Fatalf("root not absolute: %q", m.Root())
	}
	if _, err := m.Create(ctx, task, "HEAD"); err != nil {
		t.Fatalf("create under %q: %v", root, err)
	}
}

func TestRemoveRefusesIgnoredFilesUnlessDiscarded(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	exclude := filepath.Join(task.ProjectRoot, ".git", "info", "exclude")
	if err := os.WriteFile(exclude, []byte("*.env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := f.m.Create(ctx, task, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Path, "local.env"), []byte("SECRET=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = f.m.Remove(ctx, task, false, nil)
	if !errors.Is(err, ErrIgnored) || !strings.Contains(err.Error(), "local.env") {
		t.Fatalf("ignored file not protected: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.Path, "local.env")); err != nil {
		t.Fatal("ignored file deleted")
	}
	if err := f.m.Remove(ctx, task, true, nil); err != nil {
		t.Fatalf("explicit discard: %v", err)
	}
}

func TestInterruptedReconcileLeavesWorkPending(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	w, err := f.m.Create(ctx, task, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()

	// A correctly created worktree must not be undone because git could not answer.
	if err := f.store.SetWorkspaceState(w.ID, "ready", "creating", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Reconcile(stopped); err == nil {
		t.Fatal("reconcile reported success without git")
	}
	if _, state := f.state(task.ID); state != "creating" {
		t.Fatalf("creating workspace became %s", state)
	}
	if _, err := os.Stat(w.Path); err != nil {
		t.Fatal("worktree was undone")
	}

	// An interrupted removal must stay pending, not flip back to ready.
	if err := f.store.SetWorkspaceState(w.ID, "creating", "removing", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Reconcile(stopped); err == nil {
		t.Fatal("reconcile reported success without git")
	}
	if _, state := f.state(task.ID); state != "removing" {
		t.Fatalf("removing workspace became %s", state)
	}
}

// Unchanged copies of the checkout's ignored files do not block removal;
// a changed copy, or any other ignored file, still does.
func TestRemoveAllowsUnchangedCopies(t *testing.T) {
	f := setup(t)
	task := f.task("Fix login")
	if err := os.WriteFile(filepath.Join(task.ProjectRoot, ".git", "info", "exclude"), []byte("*.env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"local.env", filepath.Join("secrets", "a.env")} {
		if err := os.MkdirAll(filepath.Join(task.ProjectRoot, filepath.Dir(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(task.ProjectRoot, name), []byte("SECRET=1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w, err := f.m.Create(ctx, task, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	patterns := []string{"*.env", "secrets/*.env"} // git lists secrets/ as one ignored directory
	plan, err := PlanCopy(ctx, task.ProjectRoot, patterns)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyCopy(task.ProjectRoot, w.Path, plan.Files, false); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(w.Path, "local.env")
	if err := os.WriteFile(copied, []byte("SECRET=2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.CheckRemovable(ctx, task, false, patterns); !errors.Is(err, ErrIgnored) || !strings.Contains(err.Error(), "local.env") {
		t.Fatalf("a changed copy did not block: %v", err)
	}
	if err := os.WriteFile(copied, []byte("SECRET=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Path, "notes.env"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Remove(ctx, task, false, patterns); !errors.Is(err, ErrIgnored) || !strings.Contains(err.Error(), "notes.env") || strings.Contains(err.Error(), "local.env") {
		t.Fatalf("another ignored file did not block, or the copy did: %v", err)
	}
	if err := os.Rename(filepath.Join(w.Path, "notes.env"), filepath.Join(w.Path, "secrets", "notes.env")); err != nil {
		t.Fatal(err)
	}
	if err := f.m.CheckRemovable(ctx, task, false, patterns); !errors.Is(err, ErrIgnored) || !strings.Contains(err.Error(), "secrets/") {
		t.Fatalf("an ignored directory with another file did not block: %v", err)
	}
	if err := os.Remove(filepath.Join(w.Path, "secrets", "notes.env")); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Remove(ctx, task, false, nil); !errors.Is(err, ErrIgnored) {
		t.Fatalf("without the copy list the copy blocks: %v", err)
	}
	if err := f.m.Remove(ctx, task, false, patterns); err != nil {
		t.Fatalf("unchanged copy blocked removal: %v", err)
	}
	if _, err := os.Stat(w.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree still there: %v", err)
	}
}
