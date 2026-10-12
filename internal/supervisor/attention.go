package supervisor

import (
	"encoding/json"
	"fmt"
)

func (s *supervisor) attentionHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"attention.list": func(json.RawMessage) (any, error) { return s.store.Attention() },
		"attention.seen": with(s.seeTask),
	}
}

// seeTask records that the user has seen the task's latest ended turn, so
// it no longer asks for attention.
func (s *supervisor) seeTask(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	if err := s.store.SeeGitHubEvents(p.Task); err != nil {
		return nil, err
	}
	return nil, s.store.SeeTurn(p.Task)
}
