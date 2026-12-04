package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestArchiveAndRestoreTask(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, id := newTask(t, s)
	if task, _ := s.Task(id); task.ArchivedAt != nil {
		t.Fatalf("new task archived: %+v", task)
	}
	must(t, s.ArchiveTask(id, now))
	if task, _ := s.Task(id); task.ArchivedAt == nil || !task.ArchivedAt.Equal(now.Truncate(1e6)) {
		t.Fatalf("archived: %+v", task)
	}
	if err := s.ArchiveTask(id, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("archived twice: %v", err)
	}
	must(t, s.RestoreTask(id, now))
	if tasks, _ := s.Tasks(); len(tasks) != 1 || tasks[0].ArchivedAt != nil {
		t.Fatalf("restored: %+v", tasks)
	}
	if err := s.RestoreTask(id, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("restored twice: %v", err)
	}
	if err := s.ArchiveTask(999, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown task: %v", err)
	}
}
