package supervisor

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/NarForDev/suki/internal/ipc"
	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/workspace"
)

// maxPrompt bounds one message to the agent.
const maxPrompt = 32 << 10

type turnStartParams struct {
	Task int64  `json:"task"`
	Text string `json:"text"`
}

type taskParams struct {
	Task int64 `json:"task"`
}

// Stopped is how a stopped turn ended.
type Stopped struct {
	Task  int64  `json:"task"`
	State string `json:"state"`
}

type followParams struct {
	Task  int64 `json:"task"`
	After int64 `json:"after"`
}

type decideParams struct {
	ID       int64  `json:"id"`
	Decision string `json:"decision"`
}

func (s *supervisor) agentHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"turn.start":      with(s.startTurn),
		"turn.stop":       with(s.stopTurn),
		"session.follow":  with(s.follow),
		"approval.list":   func(json.RawMessage) (any, error) { return s.pendingApprovals() },
		"approval.decide": with(s.decide),
	}
}

func (s *supervisor) startTurn(p turnStartParams) (any, error) {
	text := strings.TrimSpace(p.Text)
	if text == "" || len(text) > maxPrompt {
		return nil, badRequest("message must be 1 to %d bytes", maxPrompt)
	}
	task, err := s.store.Task(p.Task)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	if task.State != "active" {
		return nil, ipc.Errorf("conflict", "task %d is %s; start it with `suki task start %d` first", task.ID, task.State, task.ID)
	}
	w, ok, err := s.store.LatestWorkspace(task.ID)
	if err != nil {
		return nil, err
	}
	if !ok || w.State != "ready" {
		return nil, ipc.Errorf("conflict", "task %d has no ready workspace", task.ID)
	}
	if exists, err := workspace.PathExists(w.Path); err != nil {
		return nil, err
	} else if !exists {
		return nil, ipc.Errorf("conflict", "task %d's worktree %s is missing", task.ID, w.Path)
	}
	return s.agents.Start(task.ID, w.Path, text)
}

func (s *supervisor) stopTurn(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	state, err := s.agents.Stop(p.Task)
	if err != nil {
		return nil, err
	}
	return Stopped{Task: p.Task, State: state}, nil
}

func (s *supervisor) follow(p followParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	return ipc.Stream(func(send func(any) error) error {
		err := s.agents.Follow(s.ops, p.Task, p.After, func(e store.Event) error { return send(e) })
		return translate(err)
	}), nil
}

func (s *supervisor) pendingApprovals() ([]store.Approval, error) {
	approvals, err := s.store.PendingApprovals()
	if approvals == nil {
		approvals = []store.Approval{}
	}
	return approvals, err
}

func (s *supervisor) decide(p decideParams) (any, error) {
	switch p.Decision {
	case "accept", "decline", "cancel":
	default:
		return nil, badRequest("decision must be accept, decline or cancel")
	}
	a, err := s.agents.Decide(p.ID, p.Decision)
	if err != nil {
		return nil, fmt.Errorf("approval %d: %w", p.ID, err)
	}
	return a, nil
}
