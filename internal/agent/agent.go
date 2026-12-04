// Package agent runs a task's conversation with a coding agent through a
// Provider. Each turn starts the agent in the task's worktree and stops it
// when the turn ends; the conversation continues across turns through the
// provider's thread. Every event is stored before it is published, and
// approvals are routed between the agent and the user.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

const (
	startTimeout = time.Minute
	maxOutput    = 16 << 10 // command output kept per event (the end)
	maxDiff      = 32 << 10 // diff shown with a file change approval
	maxEvent     = 64 << 10
)

// subscriberBuffer is how many live events a follower may fall behind by.
var subscriberBuffer = 1024

// StopTimeout is how long Stop waits for the agent to end an interrupted turn
// before killing it.
var StopTimeout = 10 * time.Second

var (
	// ErrConflict is a request the task's current state does not allow.
	ErrConflict = errors.New("conflict")
	// ErrLagged ends a follower that could not keep up; it should follow
	// again from the last sequence it received.
	ErrLagged = errors.New("event stream fell behind")
	// ErrUnavailable marks a provider that cannot be reached or cannot list
	// its models now, such as an Ollama server that is not running.
	ErrUnavailable = errors.New("provider unavailable")
)

// marked is an error that also matches mark with errors.Is, keeping its
// own message.
type marked struct {
	error
	mark error
}

func (e marked) Unwrap() []error { return []error{e.error, e.mark} }

type Config struct {
	Store *store.Store
	// Providers run turns; a task's conversation stays with the one it
	// started with. The first is the default.
	Providers []Provider
	// Ops is cancelled at shutdown; running turns then end as lost.
	Ops context.Context
	// Track counts a running turn as an operation in progress.
	Track func() (release func())
	// Ended, if set, is called after each turn ends and is torn down, with
	// the turn's id and how it ended. The supervisor starts queued messages
	// from it.
	Ended func(taskID, turnID int64, state string)
}

// Manager owns every task's sessions (its chats). A task's chats share its
// workspace, and any turn may write there, so only one chat of a task runs
// a turn at a time. Methods that name only a task act on its current chat,
// or on its running turn. Lock order: Manager.mu, then session.mu.
type Manager struct {
	cfg      Config
	wg       sync.WaitGroup // running turns
	mu       sync.Mutex
	sessions map[int64]*session // by session (chat) id
	held     map[int64]bool
	closed   bool // Close was called: no turn starts
}

func New(cfg Config) *Manager {
	return &Manager{cfg: cfg, sessions: map[int64]*session{}, held: map[int64]bool{}}
}

// Wait waits until every turn has ended and its agent process has exited.
func (m *Manager) Wait() { m.wg.Wait() }

// Close stops new turns from starting, then waits like Wait. At shutdown, a
// turn started after the wait would leave its agent process running.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.wg.Wait()
}

type session struct {
	m      *Manager
	id     int64
	taskID int64
	agent  Provider

	// mu guards the fields below. It is never held while waiting on the
	// agent, whose replies may arrive on the goroutine that reports events.
	fork store.Fork // how its first turn continues another chat, if it does

	mu       sync.Mutex
	threadID string
	settings Settings // for the next turn
	turn     *turn    // the running turn, or nil
	subs     map[*subscriber]struct{}
}

type turn struct {
	id       int64
	done     chan struct{}    // closed when the turn ends
	state    string           // how it ended; set before done is closed
	accepted chan struct{}    // closed once the agent has accepted the turn
	run      Run              // set once the agent has started
	pending  map[int64]string // approval id -> the agent's request key
	release  func()
}

type subscriber struct {
	c      chan store.Event
	lagged bool
}

func conflict(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// sessionLocked returns the task's current chat; m.mu must be held.
func (m *Manager) sessionLocked(taskID int64) (*session, error) { return m.chatLocked(taskID, 0) }

// chatLocked returns the task's chat with id, or its current chat if id is
// 0, creating its first if it has none; m.mu must be held.
func (m *Manager) chatLocked(taskID, id int64) (*session, error) {
	var rec store.Session
	var err error
	if id == 0 {
		rec, err = m.cfg.Store.Session(taskID, m.cfg.Providers[0].Name(), time.Now())
	} else {
		rec, err = m.cfg.Store.Chat(taskID, id)
	}
	if err != nil {
		return nil, err
	}
	if s, ok := m.sessions[rec.ID]; ok {
		return s, nil
	}
	p := m.provider(rec.Provider)
	if p == nil {
		return nil, fmt.Errorf("task %d's chat %d is with %s, which this narby cannot run", taskID, rec.ID, rec.Provider)
	}
	s := &session{m: m, id: rec.ID, taskID: taskID, agent: p, fork: rec.Fork, threadID: rec.ThreadID,
		settings: rec.Settings, subs: map[*subscriber]struct{}{}}
	m.sessions[rec.ID] = s
	return s, nil
}

// runningLocked returns the task's chat with a running turn, or nil; m.mu
// must be held.
func (m *Manager) runningLocked(taskID int64) *session {
	for _, s := range m.sessions {
		if s.taskID != taskID {
			continue
		}
		s.mu.Lock()
		running := s.turn != nil
		s.mu.Unlock()
		if running {
			return s
		}
	}
	return nil
}

// loaded reports whether any chat of the task has been used since the
// supervisor started.
func (m *Manager) loaded(taskID int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.taskID == taskID {
			return true
		}
	}
	return false
}

// running returns the task's chat with a running turn and that turn, or nils.
func (m *Manager) running(taskID int64) (*session, *turn) {
	m.mu.Lock()
	s := m.runningLocked(taskID)
	m.mu.Unlock()
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s, s.turn
}

// provider returns the provider called name, or nil.
func (m *Manager) provider(name string) Provider {
	for _, p := range m.cfg.Providers {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// Settings returns the task's provider and the settings its next turns use.
func (m *Manager) Settings(taskID int64) (Provider, Settings, error) {
	return m.ChatSettings(taskID, 0)
}

// ChatSettings is Settings for the task's chat with id (its current chat if 0).
func (m *Manager) ChatSettings(taskID, chatID int64) (Provider, Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.chatLocked(taskID, chatID)
	if err != nil {
		return nil, Settings{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agent, s.settings, nil
}

// SetSettings changes the settings of the task's next turns; a running turn
// keeps those it started with. The caller checks them against the provider.
func (m *Manager) SetSettings(taskID int64, settings Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.sessionLocked(taskID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := m.cfg.Store.SetSettings(s.id, settings); err != nil {
		return err
	}
	s.settings = settings
	return nil
}

// Hold keeps turns from starting on a task while its workspace or state
// changes. It fails if a turn is running. Release ends it.
func (m *Manager) Hold(taskID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.held[taskID] {
		return conflict("task %d is being changed", taskID)
	}
	if m.runningLocked(taskID) != nil {
		return conflict("task %d has a running turn; wait for it to finish", taskID)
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

// Start begins a turn on the task's current chat with prompt, in its
// worktree cwd. It returns once the turn is recorded; the agent starts in the
// background, and a failure to start ends the turn as failed.
func (m *Manager) Start(taskID int64, cwd, prompt string) (Started, error) {
	return m.StartChatWith(taskID, 0, cwd, prompt, TurnOptions{})
}

// StartWith is Start with options for the turn.
func (m *Manager) StartWith(taskID int64, cwd, prompt string, opts TurnOptions) (Started, error) {
	return m.StartChatWith(taskID, 0, cwd, prompt, opts)
}

// StartChat is Start on the task's chat with id (its current chat if 0).
func (m *Manager) StartChat(taskID, chatID int64, cwd, prompt string) (Started, error) {
	return m.StartChatWith(taskID, chatID, cwd, prompt, TurnOptions{})
}

// StartChatWith is StartChat with options for the turn. It fails if any chat
// of the task is running a turn: they share the worktree, and a plan-mode
// turn is no exception. A provider that cannot take options fails the turn
// rather than ignoring them. The turn.started event names the provider, and
// marks a plan-mode turn.
func (m *Manager) StartChatWith(taskID, chatID int64, cwd, prompt string, opts TurnOptions) (Started, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Started{}, conflict("the supervisor is stopping")
	}
	if m.held[taskID] {
		return Started{}, conflict("task %d is being changed", taskID)
	}
	s, err := m.chatLocked(taskID, chatID)
	if err != nil {
		return Started{}, err
	}
	if r := m.runningLocked(taskID); r != nil && r != s {
		return Started{}, conflict("task %d's chat %d is running a turn, and only one chat at a time works in a task's worktree; "+
			"wait for it, stop it with `narby stop %d`, or queue the message", taskID, r.id, taskID)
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
	t := &turn{id: turnID, done: make(chan struct{}), accepted: make(chan struct{}), pending: map[int64]string{}, release: m.cfg.Track()}
	s.turn = t
	m.wg.Add(1)
	started := map[string]any{"prompt": prompt, "provider": s.agent.Name()}
	if opts.Plan {
		started["plan"] = true
	}
	seq := s.emitLocked(t, "turn.started", started)
	if opts.Brief != "" {
		s.emitLocked(t, "notice", map[string]string{"text": "The task brief (its goal, progress notes and repository memory) was added to the agent's instructions."})
	}
	var fork store.Fork
	if s.threadID == "" && (s.fork.Native || s.fork.Replay != "") { // the chat's conversation starts as a copy
		fork = s.fork
		s.emitLocked(t, "notice", map[string]string{"text": "This chat was " + fork.Label() + "."})
	}
	go s.run(t, cwd, s.threadID, prompt, s.settings, fork, opts)
	return Started{TurnID: turnID, After: max(seq-1, 0)}, nil
}

func (s *session) run(t *turn, cwd, threadID, prompt string, settings Settings, fork store.Fork, opts TurnOptions) {
	m := s.m
	ctx, cancel := context.WithTimeout(m.cfg.Ops, startTimeout)
	defer cancel()
	run, err := s.agent.Open(ctx, cwd, handler{s, t})
	if err != nil {
		s.finish(t, "failed", fmt.Sprintf("start %s: %v", s.agent.Name(), err))
		return
	}
	if o, ok := run.(optionsRun); ok {
		o.setOptions(opts)
	} else if opts.needsOptions() {
		run.Close()
		s.finish(t, "failed", fmt.Sprintf("%s cannot run plan mode or personality profiles", s.agent.Name()))
		return
	}
	s.mu.Lock()
	if s.turn != t { // stopped while the agent was starting
		s.mu.Unlock()
		run.Close()
		return
	}
	t.run = run
	s.mu.Unlock()
	go func() {
		select {
		case <-t.done:
		case <-m.cfg.Ops.Done():
			s.finish(t, "lost", "the supervisor stopped during this turn")
		}
	}()
	var providerTurn string
	switch {
	case fork.Native:
		f, ok := run.(ForkRun)
		if !ok {
			err = fmt.Errorf("%s cannot copy a conversation", s.agent.Name())
			break
		}
		providerTurn, err = f.BeginFork(ctx, fork.Thread, prompt, settings)
		if err != nil {
			err = fmt.Errorf("fork chat %d: %w", fork.From, err)
		}
	default: // a replayed fork sends the earlier conversation first
		providerTurn, err = run.Begin(ctx, threadID, fork.Replay+prompt, settings)
	}
	if err != nil {
		s.finish(t, "failed", err.Error())
		return
	}
	if err := m.cfg.Store.SetTurnCodexID(t.id, providerTurn); err != nil {
		log.Printf("task %d: record turn: %v", s.taskID, err)
	}
	s.mu.Lock()
	close(t.accepted)
	s.mu.Unlock()
}

// Running reports whether the task has a running turn, in any chat.
func (m *Manager) Running(taskID int64) bool {
	_, t := m.running(taskID)
	return t != nil
}

// Note records an event on the task's running turn and publishes it. It
// reports false, recording nothing, if no turn is running.
func (m *Manager) Note(taskID int64, typ string, data any) bool {
	s, _ := m.running(taskID)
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
// the agent to have accepted the turn. It fails with ErrConflict if no turn is
// running or the agent refuses because the turn ended meanwhile.
func (m *Manager) Steer(taskID int64, text string) error {
	s, t := m.running(taskID)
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
	if err := t.run.Steer(ctx, text); err != nil {
		return conflict("%v", err)
	}
	s.emit(t, "steer", map[string]string{"text": text})
	return nil
}

// Stop ends the task's running turn. It asks the agent to interrupt the turn
// and waits up to StopTimeout for it to end. If the agent does not accept the
// interrupt or end the turn in time, it and every command it started are
// killed, and the turn is recorded as interrupted. It returns how
// the turn ended, which differs if it ended on its own first.
func (m *Manager) Stop(taskID int64) (state string, err error) {
	s, t := m.running(taskID)
	if t == nil {
		return "", conflict("task %d has no running turn", taskID)
	}
	ctx, cancel := context.WithTimeout(m.cfg.Ops, StopTimeout)
	defer cancel()
	name := s.agent.Name()
	reason := fmt.Sprintf("%s did not stop within %s, so it was killed", name, StopTimeout)
	select {
	case <-t.done:
		return t.state, nil
	case <-ctx.Done():
	case <-t.accepted: // the agent is running the turn; ask it to stop
		if err := t.run.Interrupt(ctx); err != nil {
			reason = fmt.Sprintf("%s did not accept the interrupt (%v), so it was killed", name, err)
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
// outcome, ends followers, and stops the agent.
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
	run := t.run
	s.mu.Unlock()
	if run != nil {
		run.Close()
	}
	t.release()
	close(t.done) // after teardown: Stop returns once the turn is over
	if s.m.cfg.Ended != nil {
		s.m.cfg.Ended(s.taskID, t.id, state)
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
// buffer is full is dropped as lagged. An event that is not stored (Seq 0),
// such as a delta, which a follower that follows again cannot get back
// either, is skipped for a follower three quarters behind: the rest of its
// buffer is kept for stored events, so a stream of deltas alone, such as a
// command's output, does not drop it.
func (s *session) publishLocked(e store.Event) {
	for sub := range s.subs {
		if e.Seq == 0 && len(sub.c) >= cap(sub.c)*3/4 {
			continue
		}
		select {
		case sub.c <- e:
		default:
			sub.lagged = true
			close(sub.c)
			delete(s.subs, sub)
		}
	}
}

// handler receives a turn's events from its agent.
type handler struct {
	s *session
	t *turn
}

func (h handler) Event(typ string, data any) { h.s.emit(h.t, typ, data) }

func (h handler) Delta(itemID, text string) { h.StepDelta("delta", itemID, text) }

func (h handler) StepDelta(typ, itemID, text string) {
	data, _ := json.Marshal(map[string]string{"item_id": itemID, "text": text})
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn == h.t {
		s.publishLocked(store.Event{TaskID: s.taskID, TurnID: h.t.id, Type: typ, At: time.Now(), Data: data})
	}
}

func (h handler) Thread(id string) {
	s := h.s
	if err := s.m.cfg.Store.SetThread(s.id, id); err != nil {
		log.Printf("task %d: record thread: %v", s.taskID, err)
	}
	s.mu.Lock()
	s.threadID = id
	s.mu.Unlock()
}

func (h handler) Approval(key string, r ApprovalRequest) bool {
	s, t := h.s, h.t
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn != t {
		return false
	}
	id, err := s.m.cfg.Store.AddApproval(t.id, r.Kind, r.Detail, r.Cwd, r.Reason, time.Now())
	if err != nil {
		log.Printf("task %d: record approval: %v", s.taskID, err)
		return false
	}
	t.pending[id] = key
	s.emitLocked(t, "approval", map[string]any{
		"approval_id": id, "kind": r.Kind, "detail": r.Detail, "cwd": r.Cwd, "reason": r.Reason, "diff": r.Diff,
	})
	return true
}

func (h handler) Resolved(key string) {
	s, t := h.s, h.t
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn != t {
		return
	}
	for id, k := range t.pending {
		if k == key {
			s.decideLocked(t, id, "expired")
		}
	}
}

func (h handler) Done(state, message string) { h.s.finish(h.t, state, message) }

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
	s, _ := m.running(a.TaskID)
	if s == nil && !m.loaded(a.TaskID) {
		return a, conflict("approval %d is %s, not pending", a.ID, a.State)
	}
	if s == nil {
		return a, conflict("approval %d is no longer pending", a.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turn
	var key string
	if t != nil {
		key, ok = t.pending[approvalID]
	}
	if t == nil || !ok || t.run == nil {
		return a, conflict("approval %d is no longer pending", a.ID)
	}
	if err := t.run.Answer(key, decision); err != nil {
		return a, err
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
	return m.FollowChat(ctx, taskID, 0, after, send)
}

// FollowChat is Follow on the task's chat with id (its current chat if 0).
func (m *Manager) FollowChat(ctx context.Context, taskID, chatID, after int64, send func(store.Event) error) error {
	m.mu.Lock()
	s, err := m.chatLocked(taskID, chatID)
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
