package supervisor

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

const maxReviewPaths = 1000

type reviewMarkParams struct {
	Task  int64    `json:"task"`
	Paths []string `json:"paths"` // relative to the worktree, as `narby diff` shows them
}

// FileReview is the review state of a file the task changed: "reviewed",
// "changed" since it was reviewed, or "unreviewed".
type FileReview struct {
	Path       string     `json:"path"`
	State      string     `json:"state"`
	ReviewedAt *time.Time `json:"reviewed_at,omitempty"`
}

// ReviewStatus is the review state of every file the task changed since its
// base commit.
type ReviewStatus struct {
	Task   int64        `json:"task"`
	Branch string       `json:"branch"`
	Base   string       `json:"base"`
	Files  []FileReview `json:"files"`
}

func (s *supervisor) reviewHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"review.mark":   with(s.markReviewed),
		"review.status": with(s.reviewStatus),
	}
}

// markReviewed records the current content of files the task changed. A
// later edit, by anyone, makes the file "changed" again.
func (s *supervisor) markReviewed(p reviewMarkParams) (any, error) {
	if len(p.Paths) == 0 || len(p.Paths) > maxReviewPaths {
		return nil, badRequest("mark 1 to %d files", maxReviewPaths)
	}
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	d, err := git.DiffSince(s.ops, w.Path, w.BaseCommit, false)
	if err != nil {
		return nil, err
	}
	changed := map[string]bool{}
	for _, f := range d.Files {
		changed[f.Path] = true
	}
	paths := make([]string, len(p.Paths))
	for i, path := range p.Paths {
		paths[i] = strings.TrimPrefix(strings.ReplaceAll(path, `\`, "/"), "./")
		if !changed[paths[i]] {
			return nil, ipc.Errorf("not_found", "task %d did not change %q; see `narby diff %d --stat`", p.Task, path, p.Task)
		}
	}
	blobs, err := git.BlobIDs(s.ops, w.Path, paths)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	reviews := make([]store.Review, len(paths))
	for i := range paths {
		reviews[i] = store.Review{Path: paths[i], Blob: blobs[i], ReviewedAt: now}
	}
	if err := s.store.MarkReviewed(p.Task, reviews); err != nil {
		return nil, err
	}
	return s.reviewStatus(taskParams{Task: p.Task})
}

// reviewStatus compares each changed file's content with the content it was
// reviewed with.
func (s *supervisor) reviewStatus(p taskParams) (any, error) {
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	d, err := git.DiffSince(s.ops, w.Path, w.BaseCommit, false)
	if err != nil {
		return nil, err
	}
	reviews, err := s.store.Reviews(p.Task)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, f := range d.Files {
		if _, ok := reviews[f.Path]; ok {
			paths = append(paths, f.Path)
		}
	}
	blobs, err := git.BlobIDs(s.ops, w.Path, paths)
	if err != nil {
		return nil, err
	}
	current := map[string]string{}
	for i, path := range paths {
		current[path] = blobs[i]
	}
	status := ReviewStatus{Task: p.Task, Branch: w.Branch, Base: w.BaseCommit, Files: []FileReview{}}
	for _, f := range d.Files {
		file := FileReview{Path: f.Path, State: "unreviewed"}
		if r, ok := reviews[f.Path]; ok {
			file.State, file.ReviewedAt = "reviewed", &r.ReviewedAt
			if current[f.Path] != r.Blob {
				file.State = "changed"
			}
		}
		status.Files = append(status.Files, file)
	}
	return status, nil
}
