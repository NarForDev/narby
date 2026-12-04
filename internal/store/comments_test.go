package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestComments(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	a, err := s.AddComment(Comment{TaskID: taskID, Path: "a.go", Start: 1, End: 2, Commit: "c1", Worktree: true, Blob: "b1", Lines: "x\ny", Body: "fix", CreatedAt: now})
	must(t, err)
	b, err := s.AddComment(Comment{TaskID: taskID, Path: "b.go", Start: 3, End: 3, Commit: "c2", Lines: "z", Body: "why", CreatedAt: now})
	must(t, err)
	if _, err := s.AddComment(Comment{TaskID: 99, Path: "a.go", Start: 1, End: 1, CreatedAt: now}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("comment on an unknown task: %v", err)
	}
	sent := now.Add(time.Minute)
	must(t, s.MarkCommentsSent([]int64{a.ID}, sent))
	must(t, s.MarkCommentsSent([]int64{a.ID}, sent.Add(time.Minute))) // keeps the first time

	all, err := s.Comments(taskID, false)
	if err != nil || len(all) != 2 || all[0].ID != a.ID || !all[0].Worktree || all[0].Lines != "x\ny" || all[0].SentAt == nil || !all[0].SentAt.Equal(sent) {
		t.Fatalf("all: %+v %v", all, err)
	}
	pending, err := s.Comments(taskID, true)
	if err != nil || len(pending) != 1 || pending[0].ID != b.ID || pending[0].SentAt != nil {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	must(t, s.RemoveComment(b.ID))
	if _, err := s.Comment(b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed comment: %v", err)
	}
	if err := s.RemoveComment(b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove twice: %v", err)
	}
}

func TestAgentReviews(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	first, err := s.AddAgentReview(AgentReview{TaskID: taskID, Provider: "codex", Base: "b", Head: "h", Fingerprint: "h:1",
		State: "completed", Findings: "ok", StartedAt: now, DurationMS: 5})
	must(t, err)
	second, err := s.AddAgentReview(AgentReview{TaskID: taskID, Provider: "claude", Model: "m", Base: "b", Head: "h", Fingerprint: "h:2",
		State: "failed", Error: "boom", StartedAt: now})
	must(t, err)
	reviews, err := s.AgentReviews(taskID)
	if err != nil || len(reviews) != 2 || reviews[0].ID != second.ID || reviews[1].Findings != "ok" || reviews[0].Error != "boom" {
		t.Fatalf("reviews: %+v %v", reviews, err)
	}
	if got, err := s.AgentReview(first.ID); err != nil || got.Fingerprint != "h:1" || !got.StartedAt.Equal(now) {
		t.Fatalf("review: %+v %v", got, err)
	}
	if _, err := s.AgentReview(99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown review: %v", err)
	}
	if _, err := s.AddAgentReview(AgentReview{TaskID: taskID, State: "running", StartedAt: now}); err == nil {
		t.Fatal("stored a review in an unknown state")
	}
}
