package supervisor

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/store"
)

type chatNewParams struct {
	Task     int64  `json:"task"`
	Provider string `json:"provider"` // the current chat's if ""
}

type chatParams struct {
	Task int64 `json:"task"`
	Chat int64 `json:"chat"`
}

type chatForkParams struct {
	Task     int64  `json:"task"`
	Chat     int64  `json:"chat"`     // the current chat if 0
	At       int64  `json:"at"`       // its latest event if 0
	Provider string `json:"provider"` // the forked chat's if ""
}

// chatHandlers manage a task's chats: several conversations sharing its
// workspace. A new, selected or forked chat becomes the task's current one,
// which the commands that name only the task address.
func (s *supervisor) chatHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"chat.list":   with(s.listChats),
		"chat.new":    with(s.newChat),
		"chat.select": with(s.selectChat),
		"chat.fork":   with(s.forkChat),
	}
}

func (s *supervisor) listChats(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	return s.store.Chats(p.Task)
}

// newChat starts a new conversation on the task, with the current chat's
// provider and settings unless another provider is named; that one starts
// with its defaults.
func (s *supervisor) newChat(p chatNewParams) (any, error) {
	current, err := s.taskSettings(p.Task)
	if err != nil {
		return nil, err
	}
	settings := current.Settings
	if p.Provider != "" && p.Provider != current.Provider {
		if err := s.knownProvider(p.Provider); err != nil {
			return nil, err
		}
		current.Provider, settings = p.Provider, agent.Settings{}
	}
	return s.store.AddChat(p.Task, current.Provider, settings, store.Fork{}, time.Now())
}

// knownProvider fails for a provider this supervisor cannot run.
func (s *supervisor) knownProvider(name string) error {
	for _, a := range providers(s.cfg) {
		if a.Name() == name {
			return nil
		}
	}
	return badRequest("unknown provider %q; use %s", name, providerNames(s.cfg))
}

func (s *supervisor) selectChat(p chatParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	if err := s.store.SelectChat(p.Task, p.Chat); err != nil {
		return nil, fmt.Errorf("chat %d of task %d: %w", p.Chat, p.Task, err)
	}
	return s.store.Chat(p.Task, p.Chat)
}

func (s *supervisor) forkChat(p chatForkParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	if p.At < 0 {
		return nil, badRequest("at must be an event sequence")
	}
	if p.Provider != "" {
		if err := s.knownProvider(p.Provider); err != nil {
			return nil, err
		}
	}
	chat, err := s.agents.ForkTo(p.Task, p.Chat, p.At, p.Provider)
	if err == store.ErrNotFound { // the chat itself; a missing event says which
		return nil, fmt.Errorf("chat %d of task %d: %w", p.Chat, p.Task, err)
	}
	return chat, err
}
