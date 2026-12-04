package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/workspace"
)

// maxPrompt bounds one message to the agent.
const maxPrompt = 32 << 10

type turnStartParams struct {
	Task int64  `json:"task"`
	Text string `json:"text"`
	// Queue stores the message, if a turn is running, to start the next turn
	// when that one completes.
	Queue bool `json:"queue"`
	// Chat is the task's chat to send to; its current chat if 0.
	Chat int64 `json:"chat"`
}

type steerParams struct {
	Task int64  `json:"task"`
	Text string `json:"text"`
}

// TurnStart is a started turn, or the queued message if one was running.
type TurnStart struct {
	agent.Started
	Queued *store.Queued `json:"queued,omitempty"`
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
	All   bool  `json:"all"`  // from the session's first event
	Chat  int64 `json:"chat"` // the task's chat to follow; its current chat if 0
}

type decideParams struct {
	ID       int64  `json:"id"`
	Decision string `json:"decision"`
}

func (s *supervisor) agentHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"turn.start":      with(s.startTurn),
		"turn.stop":       with(s.stopTurn),
		"turn.steer":      with(s.steer),
		"queue.list":      with(s.listQueue),
		"queue.clear":     with(s.clearQueue),
		"queue.send":      with(s.sendQueue),
		"session.follow":  with(s.follow),
		"approval.list":   func(json.RawMessage) (any, error) { return s.pendingApprovals() },
		"approval.decide": with(s.decide),
	}
}

func message(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", badRequest("the message is empty")
	}
	if len(text) > maxPrompt {
		return "", badRequest("message must be at most %d bytes", maxPrompt)
	}
	return text, nil
}

func (s *supervisor) startTurn(p turnStartParams) (any, error) {
	text, err := message(p.Text)
	if err != nil {
		return nil, err
	}
	if p.Queue {
		s.queueMu.Lock()
		defer s.queueMu.Unlock()
		if s.agents.Running(p.Task) {
			// Queued messages start on the current chat.
			if cur, ok, err := s.store.TaskSession(p.Task); err != nil {
				return nil, err
			} else if p.Chat != 0 && (!ok || cur.ID != p.Chat) {
				return nil, ipc.Errorf("conflict", "queued messages start on task %d's current chat; select chat %d with `narby chat select %d %d` first",
					p.Task, p.Chat, p.Task, p.Chat)
			}
			q, err := s.store.Enqueue(p.Task, text, time.Now())
			if err != nil {
				return nil, err
			}
			// If the turn ended meanwhile, turnEnded starts q once we unlock.
			s.agents.Note(p.Task, "queued", map[string]any{"id": q.ID, "text": text})
			return TurnStart{Queued: &q}, nil
		}
	}
	started, err := s.beginChatTurn(p.Task, p.Chat, text)
	if errors.Is(err, store.ErrNotFound) && p.Chat != 0 {
		err = fmt.Errorf("chat %d of task %d: %w", p.Chat, p.Task, err)
	}
	return TurnStart{Started: started}, err
}

// beginTurn starts a turn on the current chat of an active task with a
// ready worktree.
func (s *supervisor) beginTurn(taskID int64, text string) (agent.Started, error) {
	return s.beginChatTurn(taskID, 0, text)
}

// beginChatTurn is beginTurn on the task's chat with id (current if 0).
func (s *supervisor) beginChatTurn(taskID, chatID int64, text string) (agent.Started, error) {
	task, err := s.store.Task(taskID)
	if err != nil {
		return agent.Started{}, fmt.Errorf("task %d: %w", taskID, err)
	}
	if task.State != "active" {
		return agent.Started{}, ipc.Errorf("conflict", "task %d is %s; start it with `narby task start %d` first", task.ID, task.State, task.ID)
	}
	w, ok, err := s.store.LatestWorkspace(task.ID)
	if err != nil {
		return agent.Started{}, err
	}
	if !ok || w.State != "ready" {
		return agent.Started{}, ipc.Errorf("conflict", "task %d has no ready workspace", task.ID)
	}
	if exists, err := workspace.PathExists(w.Path); err != nil {
		return agent.Started{}, err
	} else if !exists {
		return agent.Started{}, ipc.Errorf("conflict", "task %d's worktree %s is missing", task.ID, w.Path)
	}
	// A task from a pull request or issue tells its agent about it once,
	// labelled as untrusted.
	text, withSource, err := s.withSource(task.ID, text)
	if err != nil {
		return agent.Started{}, err
	}
	started, err := s.startAgentTurn(task.ID, chatID, w.Path, w.BaseCommit, text)
	if err == nil && withSource {
		if markErr := s.store.MarkSourceSent(task.ID); markErr != nil {
			log.Printf("task %d: record that its source was sent: %v", task.ID, markErr) // it is sent again next turn
		}
	}
	return started, err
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

func (s *supervisor) steer(p steerParams) (any, error) {
	text, err := message(p.Text)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	return struct{}{}, s.agents.Steer(p.Task, text)
}

func (s *supervisor) listQueue(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	return s.store.Queue(p.Task)
}

func (s *supervisor) clearQueue(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	n, err := s.store.ClearQueue(p.Task)
	if err == nil && n > 0 {
		// Shown after the turn's "queued" lines; with no turn running there
		// is no turn to note it in.
		s.agents.Note(p.Task, "queue.cleared", map[string]int64{"cleared": n})
	}
	return map[string]int64{"cleared": n}, err
}

// sendQueue starts the next queued message now, as after a completed turn.
func (s *supervisor) sendQueue(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if s.agents.Running(p.Task) {
		return nil, ipc.Errorf("conflict", "task %d has a running turn; queued messages start when it completes", p.Task)
	}
	started, ok, err := s.startNext(p.Task)
	if err == nil && !ok {
		return nil, ipc.Errorf("conflict", "task %d has no queued messages", p.Task)
	}
	return started, err
}

// turnEnded starts the next queued message after a completed turn. After
// any other ending the queue waits: a stopped or failing agent is not handed
// more work until the user sends a message or `queue send`.
func (s *supervisor) turnEnded(taskID, turnID int64, state string) {
	s.planGiven(taskID, turnID, state)
	go s.delegatedTurnEnded(taskID, turnID, state) // commits, so not on the agent's goroutine
	if state != "completed" || s.ops.Err() != nil {
		return
	}
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if _, _, err := s.startNext(taskID); err != nil {
		log.Printf("task %d: start queued message: %v", taskID, err)
	}
}

// startNext starts the oldest queued message, if any; queueMu must be held.
// The message stays queued if its turn cannot start.
func (s *supervisor) startNext(taskID int64) (agent.Started, bool, error) {
	queue, err := s.store.Queue(taskID)
	if err != nil || len(queue) == 0 {
		return agent.Started{}, false, err
	}
	started, err := s.beginTurn(taskID, queue[0].Text)
	if err != nil {
		return started, false, err
	}
	return started, true, s.store.Dequeue(queue[0].ID)
}

func (s *supervisor) follow(p followParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	after := p.After
	if p.All {
		after = -1
	}
	return ipc.Stream(func(send func(any) error) error {
		err := s.agents.FollowChat(s.ops, p.Task, p.Chat, after, func(e store.Event) error { return send(e) })
		if errors.Is(err, store.ErrNotFound) {
			err = fmt.Errorf("chat %d of task %d: %w", p.Chat, p.Task, err)
		}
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
	if errors.Is(err, agent.ErrConflict) {
		return nil, err // which names the approval
	}
	if err != nil {
		return nil, fmt.Errorf("approval %d: %w", p.ID, err)
	}
	return a, nil
}
