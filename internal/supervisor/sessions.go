package supervisor

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NarForDev/suki/internal/store"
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
		"search": with(s.search),
	}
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
