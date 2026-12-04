package store

import (
	"path/filepath"
	"testing"
)

func TestQueue(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	first, err := s.Enqueue(taskID, "first", now)
	must(t, err)
	_, err = s.Enqueue(taskID, "second", now)
	must(t, err)
	queue, err := s.Queue(taskID)
	if err != nil || len(queue) != 2 || queue[0] != first || queue[1].Text != "second" {
		t.Fatalf("queue: %+v %v", queue, err)
	}
	must(t, s.Dequeue(first.ID))
	if queue, _ := s.Queue(taskID); len(queue) != 1 || queue[0].Text != "second" {
		t.Fatalf("after dequeue: %+v", queue)
	}
	if n, err := s.ClearQueue(taskID); err != nil || n != 1 {
		t.Fatalf("clear: %d %v", n, err)
	}
	if queue, _ := s.Queue(taskID); len(queue) != 0 {
		t.Fatalf("after clear: %+v", queue)
	}
}
