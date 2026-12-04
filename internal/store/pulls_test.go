package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTaskPulls(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	if _, ok, err := s.TaskPull(taskID); err != nil || ok {
		t.Fatalf("a new task has a pull request: %v %v", ok, err)
	}
	at := time.UnixMilli(time.Now().UnixMilli())
	must(t, s.SetTaskPull(taskID, TaskPull{Number: 7, URL: "https://github.com/a/b/pull/7", CreatedAt: at}))
	must(t, s.SetTaskPull(taskID, TaskPull{Number: 9, URL: "https://github.com/a/b/pull/9", CreatedAt: at}))
	if pr, ok, err := s.TaskPull(taskID); err != nil || !ok || pr.Number != 9 || !pr.CreatedAt.Equal(at) {
		t.Fatalf("pull = %+v %v %v", pr, ok, err)
	}
}
