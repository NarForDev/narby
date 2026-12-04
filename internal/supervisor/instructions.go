package supervisor

import (
	"encoding/json"
	"fmt"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/workspace"
)

// TaskInstructions are the repository instructions the task's next turn
// uses in its worktree.
type TaskInstructions struct {
	Task     int64  `json:"task"`
	Worktree string `json:"worktree"`
	agent.Instructions
}

func (s *supervisor) instructionHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"task.instructions": with(s.taskInstructions),
	}
}

func (s *supervisor) taskInstructions(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	w, ok, err := s.store.LatestWorkspace(p.Task)
	if err != nil {
		return nil, err
	}
	if !ok || w.State != "ready" {
		return nil, ipc.Errorf("conflict", "task %d has no ready workspace; start it with `narby task start %d`", p.Task, p.Task)
	}
	if exists, err := workspace.PathExists(w.Path); err != nil {
		return nil, err
	} else if !exists {
		return nil, ipc.Errorf("conflict", "task %d's worktree %s is missing", p.Task, w.Path)
	}
	provider, _, err := s.agents.Settings(p.Task)
	if err != nil {
		return nil, err
	}
	r, ok := provider.(agent.InstructionReporter)
	if !ok {
		return nil, ipc.Errorf("conflict", "%s cannot report which instruction files it loads", provider.Name())
	}
	found, err := r.Instructions(w.Path, w.BaseCommit)
	if err != nil {
		return nil, fmt.Errorf("read task %d's instruction files: %w", p.Task, err)
	}
	return TaskInstructions{Task: p.Task, Worktree: w.Path, Instructions: found}, nil
}
