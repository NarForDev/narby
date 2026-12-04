package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestSessionTurnsEventsAndApprovals(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, taskID := newTask(t, s)
	session, err := s.Session(taskID, "codex", now)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.Session(taskID, "codex", now); err != nil || again.ID != session.ID {
		t.Fatalf("second Session created another: %+v %v", again, err)
	}
	if _, err := s.Session(999, "codex", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task: %v", err)
	}
	must(t, s.SetThread(session.ID, "thread-1"))

	turn, err := s.StartTurn(session.ID, "fix it", now)
	must(t, err)
	first, err := s.AddEvent(session.ID, turn, "turn.started", []byte(`{"prompt":"fix it"}`), now)
	must(t, err)
	_, err = s.AddEvent(session.ID, turn, "message", []byte(`{"text":"done"}`), now)
	must(t, err)
	if start, err := s.LatestTurnStart(session.ID); err != nil || start != first-1 {
		t.Fatalf("latest turn start %d, want %d (%v)", start, first-1, err)
	}
	events, err := s.Events(session.ID, first)
	if err != nil || len(events) != 1 || events[0].Type != "message" || events[0].TaskID != taskID || string(events[0].Data) != `{"text":"done"}` {
		t.Fatalf("events after %d: %+v %v", first, events, err)
	}

	approval, err := s.AddApproval(turn, "command", "go test ./...", "/wt/1", "run tests", now)
	must(t, err)
	pending, err := s.PendingApprovals()
	if err != nil || len(pending) != 1 || pending[0].TaskTitle != "Fix login" || pending[0].Detail != "go test ./..." {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	must(t, s.DecideApproval(approval, "accepted", now))
	if err := s.DecideApproval(approval, "declined", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("decided twice: %v", err)
	}
	if a, _ := s.Approval(approval); a.State != "accepted" {
		t.Fatalf("approval: %+v", a)
	}
	if _, err := s.Approval(999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing approval: %v", err)
	}

	must(t, s.EndTurn(turn, "completed", "", now))
	if err := s.EndTurn(turn, "failed", "late", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("ended twice: %v", err)
	}

	// Removing the repository removes the conversation with its tasks.
	// It reports the deleted session, whose provider may keep data.
	if _, sessions, err := s.RemoveProject(p.ID); err != nil || len(sessions) != 1 ||
		sessions[0].Provider != "codex" || sessions[0].ThreadID != "thread-1" {
		t.Fatalf("remove: %+v %v", sessions, err)
	}
	if events, _ := s.Events(session.ID, 0); len(events) != 0 {
		t.Fatalf("events outlived their task: %+v", events)
	}
}

func TestRecoverTurnsMarksRunningTurnsLost(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	session, err := s.Session(taskID, "codex", now)
	must(t, err)
	done, err := s.StartTurn(session.ID, "earlier", now)
	must(t, err)
	must(t, s.EndTurn(done, "completed", "", now))
	running, err := s.StartTurn(session.ID, "interrupted by a crash", now)
	must(t, err)
	approval, err := s.AddApproval(running, "file_change", "a.go", "", "", now)
	must(t, err)

	n, err := s.RecoverTurns(now)
	if err != nil || n != 1 {
		t.Fatalf("recovered %d: %v", n, err)
	}
	if a, _ := s.Approval(approval); a.State != "expired" {
		t.Fatalf("approval: %+v", a)
	}
	events, _ := s.Events(session.ID, 0)
	if len(events) != 1 || events[0].Type != "turn.completed" || events[0].TurnID != running {
		t.Fatalf("events: %+v", events)
	}
	if err := s.EndTurn(running, "completed", "", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("lost turn still running: %v", err)
	}
	if n, _ := s.RecoverTurns(now); n != 0 {
		t.Fatalf("second recovery found %d", n)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
