package store

import (
	"path/filepath"
	"testing"
)

func TestSchemaAndRunningTurns(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	if version, latest, err := s.Schema(); err != nil || version != latest || latest != len(migrations) {
		t.Fatalf("schema %d of %d: %v", version, latest, err)
	}
	if turns, err := s.RunningTurns(); err != nil || turns == nil || len(turns) != 0 {
		t.Fatalf("no turns yet: %#v %v", turns, err)
	}

	_, taskID := newTask(t, s)
	session, err := s.Session(taskID, "codex", now)
	must(t, err)
	done, err := s.StartTurn(session.ID, "first", now)
	must(t, err)
	must(t, s.EndTurn(done, "completed", "", now))
	running, err := s.StartTurn(session.ID, "second", now)
	must(t, err)

	turns, err := s.RunningTurns()
	if err != nil || len(turns) != 1 {
		t.Fatalf("running turns: %+v %v", turns, err)
	}
	if got := turns[0]; got.TurnID != running || got.TaskID != taskID || got.Provider != "codex" || !got.StartedAt.Equal(now.Truncate(1e6)) {
		t.Fatalf("running turn: %+v", got)
	}
}
