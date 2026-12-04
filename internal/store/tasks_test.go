package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

var now = time.UnixMilli(1_700_000_000_000)

func newTask(t *testing.T, s *Store) (Project, int64) {
	t.Helper()
	p, err := s.AddProject("repo", "/repos/repo", now)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.CreateTask(p.ID, "Fix login", "fix-login", Goal{
		Objective: "Login works offline",
		Criteria:  []Criterion{{Text: "tests pass"}, {Text: "no new deps"}},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	return p, id
}

func TestTaskWithGoalAndProgressRoundTrips(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, id := newTask(t, s)
	task, err := s.Task(id)
	if err != nil || task.State != "backlog" || task.ProjectRoot != p.Root {
		t.Fatalf("task: %+v %v", task, err)
	}
	if err := s.AddProgress(id, "found the bug", now); err != nil {
		t.Fatal(err)
	}
	goal, _ := s.Goal(id)
	notes, _ := s.Progress(id)
	if goal.Objective != "Login works offline" || len(goal.Criteria) != 2 || goal.Criteria[1].Text != "no new deps" || len(notes) != 1 {
		t.Fatalf("goal=%+v notes=%+v", goal, notes)
	}
	if err := s.SetGoal(id, Goal{Objective: "Replaced"}, now); err != nil {
		t.Fatal(err)
	}
	if goal, _ := s.Goal(id); goal.Objective != "Replaced" || len(goal.Criteria) != 0 {
		t.Fatalf("goal not replaced: %+v", goal)
	}
	if err := s.AddProgress(999, "x", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("progress on missing task: %v", err)
	}
}

func TestWorkspaceLifecycleMovesTaskState(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, id := newTask(t, s)
	wsID, err := s.InsertWorkspace(id, "/wt/1/1", "narby/1-fix-login", "abc", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertWorkspace(id, "/wt/1/1b", "b", "abc", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("second live workspace allowed: %v", err)
	}
	w, _, _ := s.LatestWorkspace(id)
	if pending, _ := s.PendingWorkspaces(); len(pending) != 1 || pending[0].ID != wsID {
		t.Fatalf("pending: %+v", pending)
	}
	if err := s.WorkspaceReady(w, now); err != nil {
		t.Fatal(err)
	}
	if task, _ := s.Task(id); task.State != "active" {
		t.Fatalf("task not active: %s", task.State)
	}
	if _, _, err := s.RemoveProject(1); !errors.Is(err, ErrConflict) {
		t.Fatalf("removed project with a live workspace: %v", err)
	}
	if err := s.SetWorkspaceState(wsID, "ready", "removing", "", now); err != nil {
		t.Fatal(err)
	}
	if err := s.WorkspaceRemoved(w, now); err != nil {
		t.Fatal(err)
	}
	if task, _ := s.Task(id); task.State != "backlog" {
		t.Fatalf("task not back in backlog: %s", task.State)
	}
	if n, _, err := s.RemoveProject(1); err != nil || n != 1 {
		t.Fatalf("remove project: n=%d err=%v", n, err)
	}
	if _, err := s.Task(id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("task survived project removal: %v", err)
	}
}

func TestFinishTaskRejectsDoneTask(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, id := newTask(t, s)
	if err := s.FinishTask(id, now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(id, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("finished twice: %v", err)
	}
	if err := s.FinishTask(42, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task: %v", err)
	}
}

func TestForeignKeysAreEnforced(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	if _, err := s.CreateTask(77, "orphan", "orphan", Goal{}, now); err == nil {
		t.Fatal("created a task for a missing project")
	}
}

func TestIDsAreNeverReusedAfterRemoval(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, first := newTask(t, s)
	if _, _, err := s.RemoveProject(p.ID); err != nil {
		t.Fatal(err)
	}
	p2, second := newTask(t, s)
	if p2.ID == p.ID || second == first {
		t.Fatalf("reused ids: project %d->%d task %d->%d", p.ID, p2.ID, first, second)
	}
}

func TestWorkspaceOperationAndFinishCannotOverlap(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, id := newTask(t, s)
	if _, err := s.InsertWorkspace(id, "/wt/1/1", "b", "abc", now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(id, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("finished during workspace creation: %v", err)
	}
	other, err := s.CreateTask(p.ID, "Other", "other", Goal{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(other, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertWorkspace(other, "/wt/2/2", "c", "abc", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("workspace created for a done task: %v", err)
	}
	if latest, err := s.LatestWorkspaces(); err != nil || len(latest) != 1 || latest[id].Path != "/wt/1/1" {
		t.Fatalf("latest: %+v %v", latest, err)
	}
}
