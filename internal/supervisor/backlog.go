package supervisor

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NarForDev/narby/internal/store"
)

const (
	maxPriority    = 4 // urgent
	maxDescription = 4000
)

var labelName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,29}$`)

type taskEditParams struct {
	ID           int64    `json:"id"`
	Title        *string  `json:"title"`
	Description  *string  `json:"description"`
	Priority     *int     `json:"priority"`
	AddLabels    []string `json:"add_labels"`
	RemoveLabels []string `json:"remove_labels"`
	AddDeps      []int64  `json:"add_depends_on"`
	RemoveDeps   []int64  `json:"remove_depends_on"`
}

func (s *supervisor) backlogHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"task.edit": with(s.editTask),
	}
}

func (s *supervisor) editTask(p taskEditParams) (any, error) {
	e := store.TaskEdit{Priority: p.Priority, AddDeps: p.AddDeps, RemoveDeps: p.RemoveDeps}
	if p.Title != nil {
		title := strings.TrimSpace(*p.Title)
		if title == "" || utf8.RuneCountInString(title) > 200 {
			return nil, badRequest("title must be 1 to 200 characters")
		}
		e.Title = &title // the branch keeps the name it was created with
	}
	if p.Description != nil {
		description := strings.TrimSpace(*p.Description)
		if len(description) > maxDescription {
			return nil, badRequest("description is longer than %d bytes", maxDescription)
		}
		e.Description = &description
	}
	if p.Priority != nil && (*p.Priority < 0 || *p.Priority > maxPriority) {
		return nil, badRequest("priority must be 0 (none) to %d (urgent)", maxPriority)
	}
	var err error
	if e.AddLabels, err = labels(p.AddLabels); err != nil {
		return nil, err
	}
	if e.RemoveLabels, err = labels(p.RemoveLabels); err != nil {
		return nil, err
	}
	if err := s.store.EditTask(p.ID, e, time.Now()); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.ID, err)
	}
	return s.taskView(p.ID, true)
}

// labels normalizes label names to lower case and checks them.
func labels(names []string) ([]string, error) {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = strings.ToLower(strings.TrimSpace(n))
		if !labelName.MatchString(out[i]) {
			return nil, badRequest("label %q: labels are 1 to 30 letters, digits, '.', '_' or '-'", n)
		}
	}
	return out, nil
}

// blockers returns the tasks among deps that are not done.
func blockers(deps []int64, state func(int64) string) []int64 {
	var open []int64
	for _, d := range deps {
		if state(d) != "done" {
			open = append(open, d)
		}
	}
	return open
}
