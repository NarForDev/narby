package supervisor

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

const (
	defaultSearchLimit = 50
	maxSearchLimit     = 500
	maxSearchText      = 1000
)

type searchParams struct {
	Text     string    `json:"text"`
	Project  int64     `json:"project"`
	Task     int64     `json:"task"`
	Provider string    `json:"provider"`
	Since    time.Time `json:"since"`
	Limit    int       `json:"limit"` // 0 for the default
}

func (s *supervisor) sessionHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"search":         with(s.search),
		"session.export": with(s.export),
	}
}

// ExportPart is one message of session.export: the task first, then each
// stored event of its conversation, oldest first.
type ExportPart struct {
	Task  *ExportTask  `json:"task,omitempty"`
	Event *store.Event `json:"event,omitempty"`
}

// ExportTask is the task whose conversation is exported. Provider is empty
// if it has none yet.
type ExportTask struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Project  string `json:"project"`
	Provider string `json:"provider"`
}

// export streams a task's stored conversation. Events of a running turn
// stored after the export starts are not included.
func (s *supervisor) export(p taskParams) (any, error) {
	task, err := s.store.Task(p.Task)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	project, err := s.store.Project(task.ProjectID)
	if err != nil {
		return nil, err
	}
	session, ok, err := s.store.TaskSession(task.ID)
	if err != nil {
		return nil, err
	}
	var events []store.Event
	if ok {
		if events, err = s.store.Events(session.ID, 0); err != nil {
			return nil, err
		}
	}
	return ipc.Stream(func(send func(any) error) error {
		header := ExportTask{ID: task.ID, Title: task.Title, Project: project.Name, Provider: session.Provider}
		if err := send(ExportPart{Task: &header}); err != nil {
			return err
		}
		for i := range events {
			if err := send(ExportPart{Event: &events[i]}); err != nil {
				return err
			}
		}
		return nil
	}), nil
}

// search finds stored conversation events containing the text, newest first.
func (s *supervisor) search(p searchParams) (any, error) {
	text := strings.TrimSpace(p.Text)
	if n := utf8.RuneCountInString(text); n < 3 || len(text) > maxSearchText {
		return nil, badRequest("search text must be 3 to %d characters", maxSearchText)
	}
	limit := p.Limit
	if limit == 0 {
		limit = defaultSearchLimit
	}
	if limit < 1 || limit > maxSearchLimit {
		return nil, badRequest("limit must be between 1 and %d", maxSearchLimit)
	}
	if p.Project != 0 {
		if _, err := s.store.Project(p.Project); err != nil {
			return nil, fmt.Errorf("repo %d: %w", p.Project, err)
		}
	}
	if p.Task != 0 {
		if _, err := s.store.Task(p.Task); err != nil {
			return nil, fmt.Errorf("task %d: %w", p.Task, err)
		}
	}
	return s.store.Search(store.SearchFilter{
		Text: text, ProjectID: p.Project, TaskID: p.Task, Provider: p.Provider, Since: p.Since, Limit: limit,
	})
}
