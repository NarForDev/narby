package store

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestAttention(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, taskID := newTask(t, s)
	if got, err := s.Attention(); err != nil || len(got) != 0 {
		t.Fatalf("fresh: %+v %v", got, err)
	}
	must(t, s.SeeTurn(taskID)) // no turns: nothing to see

	session, err := s.Session(taskID, "codex", now)
	must(t, err)
	got, err := s.Attention() // a session without turns still has a provider
	if err != nil || len(got) != 1 || got[0].Provider != "codex" || got[0].TurnID != 0 || !got[0].ActiveAt.IsZero() {
		t.Fatalf("no turns: %+v %v", got, err)
	}
	first, err := s.StartTurn(session.ID, "fix it", now)
	must(t, err)
	must(t, s.SeeTurn(taskID)) // a running turn is not seen yet
	got, err = s.Attention()
	if err != nil || len(got) != 1 || got[0].TurnID != first || !got[0].ActiveAt.Equal(now) || got[0].TurnState != "running" || got[0].SeenTurn != 0 {
		t.Fatalf("running: %+v %v", got, err)
	}
	must(t, s.EndTurn(first, "completed", "", now))
	must(t, s.SeeTurn(taskID))
	second, err := s.StartTurn(session.ID, "again", now)
	must(t, err)
	must(t, s.EndTurn(second, "failed", "boom", now))

	lint, err := s.AddCheck(p.ID, "lint", []string{"lint"}, 1000, now)
	must(t, err)
	test, err := s.AddCheck(p.ID, "test", []string{"test"}, 1000, now)
	must(t, err)
	for _, r := range []CheckRun{
		{CheckID: lint.ID, TaskID: taskID, State: "failed"},
		{CheckID: lint.ID, TaskID: taskID, State: "passed"}, // fixed since
		{CheckID: test.ID, TaskID: taskID, State: "passed"},
		{CheckID: test.ID, TaskID: taskID, State: "timed_out"},
	} {
		r.StartedAt = now
		_, err := s.AddCheckRun(r)
		must(t, err)
	}
	got, err = s.Attention()
	if err != nil || len(got) != 1 {
		t.Fatalf("attention: %+v %v", got, err)
	}
	a := got[0]
	if a.TurnID != second || a.TurnState != "failed" || a.TurnError != "boom" || a.SeenTurn != first || a.PassedChecks != 1 || !slices.Equal(a.FailedChecks, []string{"test"}) {
		t.Fatalf("attention: %+v", a)
	}
	must(t, s.SeeTurn(taskID))
	if got, _ := s.Attention(); got[0].SeenTurn != second {
		t.Fatalf("after seeing: %+v", got)
	}
}
