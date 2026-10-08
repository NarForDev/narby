// Package agent runs a task's conversation with Codex. Each turn starts its
// own app-server in the task's worktree and stops it when the turn ends; the
// conversation continues across turns through Codex's thread. Every event is
// stored before it is published, and approvals are routed between Codex and
// the user.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/NarForDev/suki/internal/codex"
	"github.com/NarForDev/suki/internal/store"
)

const (
	provider     = "codex"
	startTimeout = time.Minute
	maxOutput    = 16 << 10 // command output kept per event (the end)
	maxDiff      = 32 << 10 // diff shown with a file change approval
	maxEvent     = 64 << 10
)

// subscriberBuffer is how many live events a follower may fall behind by.
var subscriberBuffer = 1024

// StopTimeout is how long Stop waits for Codex to end an interrupted turn
// before killing its app-server.
var StopTimeout = 10 * time.Second

var (
	// ErrConflict is a request the task's current state does not allow.
	ErrConflict = errors.New("conflict")
	// ErrLagged ends a follower that could not keep up; it should follow
	// again from the last sequence it received.
	ErrLagged = errors.New("event stream fell behind")
)

type Config struct {
	Store       *store.Store
	Codex       []string // app-server command; codex.DefaultCommand if nil
	SukiVersion string
	// Ops is cancelled at shutdown; running turns then end as lost.
	Ops context.Context
	// Track counts a running turn as an operation in progress.
	Track func() (release func())
	// Ended, if set, is called after each turn ends and is torn down, with
	// how it ended. The supervisor starts queued messages from it.
	Ended func(taskID int64, state string)
}

// Manager owns every task's session. Lock order: Manager.mu, then session.mu.
type Manager struct {
	cfg      Config
	wg       sync.WaitGroup // running turns
	mu       sync.Mutex
	sessions map[int64]*session // by task
	held     map[int64]bool
}

func New(cfg Config) *Manager {
	return &Manager{cfg: cfg, sessions: map[int64]*session{}, held: map[int64]bool{}}
}

// Wait waits until every turn has ended and its app-server has exited.
func (m *Manager) Wait() { m.wg.Wait() }

type session struct {
	m      *Manager
	id     int64
	taskID int64

	// mu guards the fields below. It is never held while waiting on Codex:
	// Codex's replies arrive on the goroutine that delivers its notifications.
	mu       sync.Mutex
	threadID string
	turn     *turn // the running turn, or nil
	subs     map[*subscriber]struct{}
}

type turn struct {
	id       int64
	done     chan struct{} // closed when the turn ends
	state    string        // how it ended; set before done is closed
	accepted chan struct{} // closed once srv and codexID are set
	srv      *codex.Server
	codexID  string                        // Codex's id for the turn
	pending  map[int64]json.RawMessage     // approval id -> Codex request id
	files    map[string][]codex.FileChange // fileChange item id -> changes
	release  func()
}

type subscriber struct {
	c      chan store.Event
	lagged bool
}

func conflict(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// sessionLocked returns the task's session; m.mu must be held.
func (m *Manager) sessionLocked(taskID int64) (*session, error) {
	if s, ok := m.sessions[taskID]; ok {
		return s, nil
	}
	rec, err := m.cfg.Store.Session(taskID, provider, time.Now())
	if err != nil {
		return nil, err
	}
	s := &session{m: m, id: rec.ID, taskID: taskID, threadID: rec.ThreadID, subs: map[*subscriber]struct{}{}}
	m.sessions[taskID] = s
	return s, nil
}

// Hold keeps turns from starting on a task while its workspace or state
// changes. It fails if a turn is running. Release ends it.
func (m *Manager) Hold(taskID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.held[taskID] {
		return conflict("task %d is being changed", taskID)
	}
	if s, ok := m.sessions[taskID]; ok {
		s.mu.Lock()
		running := s.turn != nil
		s.mu.Unlock()
		if running {
			return conflict("task %d has a running turn; wait for it to finish", taskID)
		}
	}
	m.held[taskID] = true
	return nil
}

func (m *Manager) Release(taskID int64) {
	m.mu.Lock()
	delete(m.held, taskID)
	m.mu.Unlock()
}

// Started is a turn that has begun. Following from After shows all of it.
type Started struct {
	TurnID int64 `json:"turn_id"`
	After  int64 `json:"after"`
}

// Start begins a turn on the task with prompt, in its worktree cwd. It
// returns once the turn is recorded; Codex starts in the background, and a
// failure to start ends the turn as failed.
func (m *Manager) Start(taskID int64, cwd, prompt string) (Started, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.held[taskID] {
		return Started{}, conflict("task %d is being changed", taskID)
	}
	s, err := m.sessionLocked(taskID)
	if err != nil {
		return Started{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn != nil {
		return Started{}, conflict("task %d already has a running turn", taskID)
	}
	turnID, err := m.cfg.Store.StartTurn(s.id, prompt, time.Now())
	if err != nil {
		return Started{}, err
	}
	t := &turn{id: turnID, done: make(chan struct{}), accepted: make(chan struct{}), pending: map[int64]json.RawMessage{}, files: map[string][]codex.FileChange{}, release: m.cfg.Track()}
	s.turn = t
	m.wg.Add(1)
	seq := s.emitLocked(t, "turn.started", map[string]string{"prompt": prompt})
	go s.run(t, cwd, s.threadID, prompt)
	return Started{TurnID: turnID, After: max(seq-1, 0)}, nil
}

func (s *session) run(t *turn, cwd, threadID, prompt string) {
	m := s.m
	ctx, cancel := context.WithTimeout(m.cfg.Ops, startTimeout)
	defer cancel()
	srv, err := codex.Start(ctx, codex.Options{
		Command: m.cfg.Codex, SukiVersion: m.cfg.SukiVersion,
		Notify:  func(n codex.Notification) { s.notify(t, n) },
		Request: func(r codex.Request) bool { return s.request(t, r) },
	})
	if err != nil {
		s.finish(t, "failed", fmt.Sprintf("start codex: %v", err))
		return
	}
	s.mu.Lock()
	if s.turn != t { // stopped while Codex was starting
		s.mu.Unlock()
		srv.Close()
		return
	}
	t.srv = srv
	s.mu.Unlock()
	go func() {
		select {
		case <-srv.Done():
			s.finish(t, "failed", fmt.Sprintf("codex stopped: %v", srv.Err()))
		case <-m.cfg.Ops.Done():
			s.finish(t, "lost", "the supervisor stopped during this turn")
		}
	}()

	policy := codex.Policy{Sandbox: "workspace-write", Approval: "on-request"}
	if runtime.GOOS == "windows" {
		status, err := srv.SandboxReadiness(ctx)
		if err != nil || status != "ready" {
			if err != nil {
				status = err.Error()
			}
			policy = codex.Policy{Sandbox: "read-only", Approval: "untrusted"}
			s.emit(t, "notice", map[string]string{"text": "Codex's Windows sandbox is not ready (" + status +
				"), so this turn is read-only and asks before almost every command. Run `codex` once to set the sandbox up."})
		}
	}
	if threadID != "" {
		if err := srv.ResumeThread(ctx, threadID, cwd, policy); err != nil {
			s.emit(t, "notice", map[string]string{"text": fmt.Sprintf("Could not resume the earlier conversation (%v); starting a new one.", err)})
			threadID = ""
		}
	}
	if threadID == "" {
		if threadID, err = srv.StartThread(ctx, cwd, policy); err != nil {
			s.finish(t, "failed", fmt.Sprintf("start conversation: %v", err))
			return
		}
		if err := m.cfg.Store.SetThread(s.id, threadID); err != nil {
			log.Printf("task %d: record thread: %v", s.taskID, err)
		}
		s.mu.Lock()
		s.threadID = threadID
		s.mu.Unlock()
	}
	codexTurn, err := srv.StartTurn(ctx, threadID, cwd, prompt, policy)
	if err != nil {
		s.finish(t, "failed", fmt.Sprintf("start turn: %v", err))
		return
	}
	if err := m.cfg.Store.SetTurnCodexID(t.id, codexTurn); err != nil {
		log.Printf("task %d: record turn: %v", s.taskID, err)
	}
	s.mu.Lock()
	t.codexID = codexTurn
	close(t.accepted)
	s.mu.Unlock()
}

// Running reports whether the task has a running turn.
func (m *Manager) Running(taskID int64) bool {
	m.mu.Lock()
	s := m.sessions[taskID]
	m.mu.Unlock()
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn != nil
}

// Note records an event on the task's running turn and publishes it. It
// reports false, recording nothing, if no turn is running.
func (m *Manager) Note(taskID int64, typ string, data any) bool {
	m.mu.Lock()
	s := m.sessions[taskID]
	m.mu.Unlock()
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn == nil {
		return false
	}
	s.emitLocked(s.turn, typ, data)
	return true
}

// Steer adds text to the task's running turn, waiting up to StopTimeout for
// Codex to have accepted the turn. It fails with ErrConflict if no turn is
// running or Codex refuses because the turn ended meanwhile.
func (m *Manager) Steer(taskID int64, text string) error {
	m.mu.Lock()
	s := m.sessions[taskID]
	m.mu.Unlock()
	var t *turn
	if s != nil {
		s.mu.Lock()
		t = s.turn
		s.mu.Unlock()
	}
	if t == nil {
		return conflict("task %d has no running turn", taskID)
	}
	ctx, cancel := context.WithTimeout(m.cfg.Ops, StopTimeout)
	defer cancel()
	select {
	case <-t.accepted:
	case <-t.done:
		return conflict("task %d's turn has ended", taskID)
	case <-ctx.Done():
		return conflict("task %d's turn has not started yet", taskID)
	}
	s.mu.Lock()
	srv, threadID, codexID := t.srv, s.threadID, t.codexID
	s.mu.Unlock()
	if err := srv.Steer(ctx, threadID, codexID, text); err != nil {
		return conflict("Codex did not take the message: %v", err)
	}
	s.emit(t, "steer", map[string]string{"text": text})
	return nil
}

// Stop ends the task's running turn. It asks Codex to interrupt the turn and
// waits up to StopTimeout for it to end. If Codex does not accept the
// interrupt or end the turn in time, its app-server and every command it
// started are killed, and the turn is recorded as interrupted. It returns how
// the turn ended, which differs if it ended on its own first.
func (m *Manager) Stop(taskID int64) (state string, err error) {
	m.mu.Lock()
	s := m.sessions[taskID]
	m.mu.Unlock()
	var t *turn
	if s != nil {
		s.mu.Lock()
		t = s.turn
		s.mu.Unlock()
	}
	if t == nil {
		return "", conflict("task %d has no running turn", taskID)
	}
	ctx, cancel := context.WithTimeout(m.cfg.Ops, StopTimeout)
	defer cancel()
	reason := fmt.Sprintf("Codex did not stop within %s, so it was killed", StopTimeout)
	select {
	case <-t.done:
		return t.state, nil
	case <-ctx.Done():
	case <-t.accepted: // Codex is running the turn; ask it to stop
		s.mu.Lock()
		srv, threadID, codexID := t.srv, s.threadID, t.codexID
		s.mu.Unlock()
		if err := srv.Interrupt(ctx, threadID, codexID); err != nil {
			reason = fmt.Sprintf("Codex did not accept the interrupt (%v), so it was killed", err)
		} else {
			select {
			case <-t.done:
				return t.state, nil
			case <-ctx.Done():
			}
		}
	}
	s.finish(t, "interrupted", reason)
	<-t.done // finish does nothing if the turn already ended
	return t.state, nil
}

// finish ends the turn once: it expires unanswered approvals, records the
// outcome, ends followers, and stops the app-server.
func (s *session) finish(t *turn, state, message string) {
	s.mu.Lock()
	if s.turn != t {
		s.mu.Unlock()
		return
	}
	for id := range t.pending {
		s.decideLocked(t, id, "expired")
	}
	if err := s.m.cfg.Store.EndTurn(t.id, state, message, time.Now()); err != nil {
		log.Printf("task %d: end turn %d: %v", s.taskID, t.id, err)
	}
	s.emitLocked(t, "turn.completed", map[string]string{"state": state, "error": message})
	s.turn = nil
	t.state = state
	for sub := range s.subs {
		close(sub.c)
		delete(s.subs, sub)
	}
	srv := t.srv
	s.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
	t.release()
	close(t.done) // after teardown: Stop returns once the turn is over
	if s.m.cfg.Ended != nil {
		s.m.cfg.Ended(s.taskID, state)
	}
	s.m.wg.Done()
}

// emit stores an event for the running turn t and publishes it.
func (s *session) emit(t *turn, typ string, data any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn == t {
		s.emitLocked(t, typ, data)
	}
}

func (s *session) emitLocked(t *turn, typ string, data any) int64 {
	raw, err := json.Marshal(data)
	if err != nil || len(raw) > maxEvent {
		raw, _ = json.Marshal(map[string]any{"truncated": true})
	}
	now := time.Now()
	seq, err := s.m.cfg.Store.AddEvent(s.id, t.id, typ, raw, now)
	if err != nil {
		log.Printf("task %d: store %s event: %v", s.taskID, typ, err)
	}
	s.publishLocked(store.Event{Seq: seq, TaskID: s.taskID, TurnID: t.id, Type: typ, At: now, Data: raw})
	return seq
}

// publishLocked sends e to every follower without waiting. A follower whose
// buffer is full is dropped as lagged.
func (s *session) publishLocked(e store.Event) {
	for sub := range s.subs {
		select {
		case sub.c <- e:
		default:
			sub.lagged = true
			close(sub.c)
			delete(s.subs, sub)
		}
	}
}

func (s *session) notify(t *turn, n codex.Notification) {
	switch n.Method {
	case "item/agentMessage/delta":
		var d codex.Delta
		if json.Unmarshal(n.Params, &d) == nil {
			data, _ := json.Marshal(map[string]string{"item_id": d.ItemID, "text": d.Delta})
			s.mu.Lock()
			if s.turn == t {
				s.publishLocked(store.Event{TaskID: s.taskID, TurnID: t.id, Type: "delta", At: time.Now(), Data: data})
			}
			s.mu.Unlock()
		}
	case "item/started":
		var it codex.ItemNotification
		if json.Unmarshal(n.Params, &it) != nil {
			return
		}
		switch it.Item.Type {
		case "commandExecution":
			s.emit(t, "command.started", map[string]string{"item_id": it.Item.ID, "command": it.Item.Command, "cwd": it.Item.Cwd})
		case "fileChange":
			s.mu.Lock()
			t.files[it.Item.ID] = it.Item.Changes
			s.mu.Unlock()
		}
	case "item/completed":
		var it codex.ItemNotification
		if json.Unmarshal(n.Params, &it) == nil {
			s.completed(t, it.Item)
		}
	case "turn/completed":
		var tn codex.TurnNotification
		if json.Unmarshal(n.Params, &tn) != nil {
			return
		}
		state := tn.Turn.Status
		if state != "completed" && state != "interrupted" {
			state = "failed"
		}
		var message string
		if tn.Turn.Error != nil {
			message = tn.Turn.Error.Message
		}
		s.finish(t, state, message)
	case "error":
		var e codex.ErrorNotification
		if json.Unmarshal(n.Params, &e) == nil && !e.WillRetry {
			s.emit(t, "error", map[string]string{"message": e.Error.Message})
		}
	case "serverRequest/resolved":
		var r codex.RequestResolved
		if json.Unmarshal(n.Params, &r) != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.turn != t {
			return
		}
		for id, rpcID := range t.pending {
			if string(rpcID) == string(r.RequestID) {
				s.decideLocked(t, id, "expired")
			}
		}
	}
}

func (s *session) completed(t *turn, item codex.Item) {
	switch item.Type {
	case "agentMessage":
		s.emit(t, "message", map[string]string{"item_id": item.ID, "text": item.Text})
	case "reasoning":
		if len(item.Summary) > 0 {
			s.emit(t, "reasoning", map[string]string{"text": strings.Join(item.Summary, "\n")})
		}
	case "commandExecution":
		var output string
		if item.AggregatedOutput != nil {
			output = tail(*item.AggregatedOutput, maxOutput)
		}
		s.emit(t, "command", map[string]any{
			"item_id": item.ID, "command": item.Command, "cwd": item.Cwd, "status": item.Status,
			"exit_code": item.ExitCode, "duration_ms": item.DurationMs, "output": output,
		})
	case "fileChange":
		changes := make([]map[string]string, len(item.Changes))
		for i, c := range item.Changes {
			changes[i] = map[string]string{"path": c.Path, "kind": c.Kind.Type}
		}
		s.emit(t, "file_change", map[string]any{"item_id": item.ID, "status": item.Status, "changes": changes})
	case "userMessage":
		// already recorded as the turn's prompt
	default:
		detail := item.Query
		if item.Tool != "" {
			detail = item.Server + "/" + item.Tool
		}
		s.emit(t, "item", map[string]string{"item_type": item.Type, "detail": detail})
	}
}

// request records an approval request from Codex. It reports false for
// requests Suki does not handle, which are then refused.
func (s *session) request(t *turn, r codex.Request) bool {
	var kind, detail, cwd, reason, diff string
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn != t {
		return false
	}
	switch r.Method {
	case "item/commandExecution/requestApproval":
		var p codex.CommandApproval
		if json.Unmarshal(r.Params, &p) != nil {
			return false
		}
		kind, detail, cwd, reason = "command", p.Command, p.Cwd, p.Reason
		if detail == "" {
			detail = "(command not given)"
		}
	case "item/fileChange/requestApproval":
		var p codex.FileChangeApproval
		if json.Unmarshal(r.Params, &p) != nil {
			return false
		}
		var paths, diffs []string
		for _, c := range t.files[p.ItemID] {
			paths = append(paths, c.Path)
			diffs = append(diffs, "--- "+c.Path+"\n"+c.Diff)
		}
		kind, reason, diff = "file_change", p.Reason, head(strings.Join(diffs, "\n"), maxDiff)
		detail = strings.Join(paths, ", ")
		if detail == "" {
			detail = "(files not given)"
		}
		if p.GrantRoot != "" {
			detail += " and write access to " + p.GrantRoot
		}
	default:
		return false
	}
	id, err := s.m.cfg.Store.AddApproval(t.id, kind, detail, cwd, reason, time.Now())
	if err != nil {
		log.Printf("task %d: record approval: %v", s.taskID, err)
		return false
	}
	t.pending[id] = r.ID
	s.emitLocked(t, "approval", map[string]any{
		"approval_id": id, "kind": kind, "detail": detail, "cwd": cwd, "reason": reason, "diff": diff,
	})
	return true
}

var decisions = map[string]string{"accept": "accepted", "decline": "declined", "cancel": "cancelled"}

// Decide answers a pending approval: "accept", "decline" (the agent continues
// without it) or "cancel" (the turn ends).
func (m *Manager) Decide(approvalID int64, decision string) (store.Approval, error) {
	state, ok := decisions[decision]
	if !ok {
		return store.Approval{}, fmt.Errorf("unknown decision %q", decision)
	}
	a, err := m.cfg.Store.Approval(approvalID)
	if err != nil {
		return a, err
	}
	m.mu.Lock()
	s := m.sessions[a.TaskID]
	m.mu.Unlock()
	if s == nil {
		return a, conflict("approval %d is %s, not pending", a.ID, a.State)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turn
	if t == nil || t.srv == nil || t.pending[approvalID] == nil {
		return a, conflict("approval %d is no longer pending", a.ID)
	}
	if err := t.srv.Reply(t.pending[approvalID], codex.ApprovalDecision{Decision: decision}); err != nil {
		return a, fmt.Errorf("answer codex: %w", err)
	}
	s.decideLocked(t, approvalID, state)
	a.State = state
	return a, nil
}

func (s *session) decideLocked(t *turn, id int64, state string) {
	delete(t.pending, id)
	if err := s.m.cfg.Store.DecideApproval(id, state, time.Now()); err != nil {
		log.Printf("task %d: decide approval %d: %v", s.taskID, id, err)
	}
	s.emitLocked(t, "approval.decided", map[string]any{"approval_id": id, "state": state})
}

// Follow sends the task's events after sequence after (from the start of its
// latest turn if after is 0, of the session if negative), then live events
// until the running turn ends.
// Deltas, which are not stored, have sequence 0. It returns ErrLagged if send
// fell too far behind, and stops when ctx ends.
func (m *Manager) Follow(ctx context.Context, taskID, after int64, send func(store.Event) error) error {
	m.mu.Lock()
	s, err := m.sessionLocked(taskID)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	s.mu.Lock()
	switch {
	case after < 0: // the whole session
		after = 0
	case after == 0:
		if after, err = m.cfg.Store.LatestTurnStart(s.id); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	// Read history and subscribe under the lock: no event is missed or repeated.
	history, err := m.cfg.Store.Events(s.id, after)
	var sub *subscriber
	if err == nil && s.turn != nil {
		sub = &subscriber{c: make(chan store.Event, subscriberBuffer)}
		s.subs[sub] = struct{}{}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if sub != nil {
		defer func() {
			s.mu.Lock()
			delete(s.subs, sub)
			s.mu.Unlock()
		}()
	}
	for _, e := range history {
		if err := send(e); err != nil {
			return err
		}
	}
	if sub == nil {
		return nil
	}
	for {
		select {
		case e, ok := <-sub.c:
			if !ok {
				s.mu.Lock()
				lagged := sub.lagged
				s.mu.Unlock()
				if lagged {
					return ErrLagged
				}
				return nil
			}
			if err := send(e); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
