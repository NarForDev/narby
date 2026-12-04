package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestPlanLifecycle(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	session, err := s.Session(taskID, "codex", now)
	must(t, err)
	turn := func(at time.Time, plan bool, state string, events ...[2]string) {
		t.Helper()
		id, err := s.StartTurn(session.ID, "p", at)
		must(t, err)
		started := `{"prompt":"p"}`
		if plan {
			started = `{"prompt":"p","plan":true}`
		}
		_, err = s.AddEvent(session.ID, id, "turn.started", []byte(started), at)
		must(t, err)
		for _, e := range events {
			_, err = s.AddEvent(session.ID, id, e[0], []byte(`{"text":"`+e[1]+`"}`), at)
			must(t, err)
		}
		must(t, s.EndTurn(id, state, "", at))
	}

	if _, err := s.Plan(taskID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no plan: %v", err)
	}
	if _, err := s.StartPlan(999, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("plan for a missing task: %v", err)
	}
	turn(now, true, "completed", [2]string{"message", "before plan mode"})
	later := now.Add(time.Second)
	p, err := s.StartPlan(taskID, later)
	if err != nil || p.State != "planning" || p.Text != "" {
		t.Fatalf("started: %+v %v", p, err)
	}
	if _, err := s.ApprovePlan(taskID, "", later); !errors.Is(err, ErrConflict) {
		t.Fatalf("approved with nothing proposed: %v", err)
	}

	// The last plan event wins over messages; failed and ordinary turns
	// propose nothing.
	turn(later, true, "completed", [2]string{"message", "thinking"}, [2]string{"plan", "the plan"}, [2]string{"message", "stopping"})
	turn(later, true, "failed", [2]string{"message", "half a plan"})
	turn(later, false, "completed", [2]string{"message", "not a plan"})
	read, err := s.Plan(taskID)
	if err != nil || read.Text != "the plan" || read.ID != PlanID("the plan") || len(read.ID) != 13 {
		t.Fatalf("proposed: %+v %v", read, err)
	}

	// A plan proposed after the user read one is not approved by the
	// earlier plan's id.
	turn(later, true, "completed", [2]string{"message", "a better plan"})
	if _, err := s.ApprovePlan(taskID, read.ID, later); !errors.Is(err, ErrConflict) {
		t.Fatalf("approved a plan the user did not read: %v", err)
	}
	p, err = s.ApprovePlan(taskID, PlanID("a better plan"), later)
	if err != nil || p.State != "approved" || p.Text != "a better plan" || p.ApprovedAt == nil {
		t.Fatalf("approved: %+v %v", p, err)
	}
	turn(later, true, "completed", [2]string{"message", "after approval"})
	if p, _ := s.Plan(taskID); p.Text != "a better plan" {
		t.Fatalf("the approved plan changed: %+v", p)
	}
	must(t, s.FinishPlan(taskID))
	if err := s.FinishPlan(taskID); !errors.Is(err, ErrConflict) {
		t.Fatalf("finished twice: %v", err)
	}
	if p, _ := s.Plan(taskID); p.State != "done" {
		t.Fatalf("finished: %+v", p)
	}
	must(t, s.RemovePlan(taskID))
	if err := s.RemovePlan(taskID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
}

func TestPersonalities(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	if _, err := s.AddPersonality("terse", "Be brief.", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPersonality("terse", "Again.", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	if p, err := s.Personality("terse"); err != nil || p.Instructions != "Be brief." {
		t.Fatalf("get: %+v %v", p, err)
	}
	if list, err := s.Personalities(); err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	must(t, s.RemovePersonality("terse"))
	if _, err := s.Personality("terse"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed: %v", err)
	}
}
