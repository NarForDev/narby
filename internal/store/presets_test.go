package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestPresets(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	fast := Preset{Name: "fast", Provider: "codex", Settings: Settings{Model: "small", Effort: "low"}, Description: "quick fixes"}
	if err := s.AddPreset(fast); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPreset(Preset{Name: "fast", Provider: "claude"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	if p, err := s.Preset("fast"); err != nil || p != fast {
		t.Fatalf("preset: %+v %v", p, err)
	}
	if _, err := s.Preset("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}

	// An import with a conflict stores nothing; with replace, everything.
	deep := Preset{Name: "deep", Provider: "claude", Settings: Settings{Effort: "high"}}
	changed := Preset{Name: "fast", Provider: "claude"}
	if err := s.ImportPresets([]Preset{deep, changed}, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting import: %v", err)
	}
	if list, err := s.Presets(); err != nil || len(list) != 1 || list[0] != fast {
		t.Fatalf("after failed import: %+v %v", list, err)
	}
	if err := s.ImportPresets([]Preset{deep, changed}, true); err != nil {
		t.Fatal(err)
	}
	if list, err := s.Presets(); err != nil || len(list) != 2 || list[0] != deep || list[1] != changed {
		t.Fatalf("after replace: %+v %v", list, err)
	}

	// A task created with a session gets both, or neither.
	project, err := s.AddProject("r", t.TempDir(), now)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.CreateTaskWithSession(project.ID, "Fix", "fix", Goal{}, "claude", Settings{Effort: "high"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if rec, err := s.Session(id, "codex", now); err != nil || rec.Provider != "claude" || rec.Effort != "high" {
		t.Fatalf("session %+v %v", rec, err)
	}
	if _, err := s.CreateTaskWithSession(project.ID+1, "Fix", "fix", Goal{}, "claude", Settings{}, now); err == nil {
		t.Fatal("created a task in a missing project")
	}

	if err := s.RemovePreset("fast"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemovePreset("fast"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
}
