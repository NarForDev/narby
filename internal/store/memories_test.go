package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestMemories(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, err := s.AddProject("repo", "/repo", now)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.AddProject("other", "/other", now)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(p.ID, "Fix", "fix", Goal{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMemory(p.ID, 0, "user", "Reports use decimal, never float", now); err != nil {
		t.Fatal(err)
	}
	agentNote, err := s.AddMemory(p.ID, task, "codex", "ExportCSV streams rows", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMemory(other.ID, 0, "user", "elsewhere", now); err != nil {
		t.Fatal(err)
	}

	all, err := s.Memories(p.ID, "", 10)
	if err != nil || len(all) != 2 || all[0].ID != agentNote.ID || all[0].TaskID != task || all[0].Source != "codex" || all[1].TaskID != 0 {
		t.Fatalf("all, newest first: %+v %v", all, err)
	}
	if found, _ := s.Memories(p.ID, "DECIMAL", 10); len(found) != 1 || found[0].Source != "user" {
		t.Fatalf("search ignoring case: %+v", found)
	}
	if one, _ := s.Memories(p.ID, "", 1); len(one) != 1 {
		t.Fatalf("limit: %+v", one)
	}
	if err := s.RemoveMemory(other.ID, agentNote.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove from the wrong project: %v", err)
	}
	if err := s.RemoveMemory(p.ID, agentNote.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.Memories(p.ID, "", 10); len(left) != 1 {
		t.Fatalf("after remove: %+v", left)
	}
}
