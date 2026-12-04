package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestReviews(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, taskID := newTask(t, s)
	other, err := s.CreateTask(p.ID, "Other", "other", Goal{}, now)
	must(t, err)
	must(t, s.MarkReviewed(taskID, []Review{{Path: "a.go", Blob: "1", ReviewedAt: now}, {Path: "gone.go", ReviewedAt: now}}))
	must(t, s.MarkReviewed(other, []Review{{Path: "a.go", Blob: "x", ReviewedAt: now}}))
	later := now.Add(time.Minute)
	must(t, s.MarkReviewed(taskID, []Review{{Path: "a.go", Blob: "2", ReviewedAt: later}}))

	reviews, err := s.Reviews(taskID)
	if err != nil || len(reviews) != 2 || reviews["a.go"].Blob != "2" || !reviews["a.go"].ReviewedAt.Equal(later) ||
		reviews["gone.go"].Blob != "" {
		t.Fatalf("reviews: %+v %v", reviews, err)
	}
	if none, err := s.Reviews(99); err != nil || len(none) != 0 {
		t.Fatalf("unknown task: %+v %v", none, err)
	}
}
