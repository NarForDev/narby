package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

func (s *supervisor) archiveHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"task.archive": with(s.archiveTask),
		"task.restore": with(s.restoreTask),
	}
}

// archiveTask hides a task from lists. Its worktree, branch and conversation
// are kept. It fails while a turn or checks run on the task.
func (s *supervisor) archiveTask(p idParams) (any, error) {
	if err := s.agents.Hold(p.ID); err != nil {
		return nil, translate(err)
	}
	defer s.agents.Release(p.ID)
	err := s.store.ArchiveTask(p.ID, time.Now())
	if errors.Is(err, store.ErrConflict) {
		return nil, ipc.Errorf("conflict", "task %d is already archived", p.ID)
	}
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.ID, err)
	}
	return s.taskView(p.ID, false)
}

func (s *supervisor) restoreTask(p idParams) (any, error) {
	err := s.store.RestoreTask(p.ID, time.Now())
	if errors.Is(err, store.ErrConflict) {
		return nil, ipc.Errorf("conflict", "task %d is not archived", p.ID)
	}
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.ID, err)
	}
	return s.taskView(p.ID, false)
}
