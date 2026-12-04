package store

import (
	"path/filepath"
	"testing"
)

func TestTaskSources(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	if _, ok, err := s.TaskSource(taskID); err != nil || ok {
		t.Fatalf("a new task has a source: %v %v", ok, err)
	}

	// A base recorded first is kept; a later one does not replace it.
	must(t, s.SetTaskBase(taskID, "main"))
	must(t, s.SetTaskBase(taskID, "other"))
	if src, ok, err := s.TaskSource(taskID); err != nil || !ok || src.BaseRef != "main" || src.Kind != "" {
		t.Fatalf("base only: %+v %v %v", src, ok, err)
	}

	issue := TaskSource{Kind: "issue", Number: 12, URL: "https://github.com/a/b/issues/12", Title: "Bug", Body: "steps",
		StartRef: "dev", BaseRef: "dev", FromFork: true}
	must(t, s.SetTaskSource(taskID, issue))
	must(t, s.MarkSourceSent(taskID))
	issue.ContextSent = true
	if src, _, err := s.TaskSource(taskID); err != nil || src != issue {
		t.Fatalf("source = %+v, %v; want %+v", src, err, issue)
	}
}
