package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// Session is one of a task's conversations with a provider: a chat. A task
// may have several, sharing its workspace; commands that name only the task
// address its current chat, which is its first unless another is selected.
type Session struct {
	ID       int64  `json:"id"`
	TaskID   int64  `json:"task_id"`
	Provider string `json:"provider"`
	ThreadID string `json:"thread_id"`
	Settings
	Current   bool      `json:"current"`
	CreatedAt time.Time `json:"created_at"`
	Fork
}

// Fork is where a forked chat came from. Native means the provider copies
// the conversation itself (from Thread, at the chat's first turn);
// otherwise Replay, the earlier conversation as text, is sent before the
// first turn's prompt.
type Fork struct {
	From   int64  `json:"forked_from,omitempty"` // the chat; 0 if not forked or that chat is gone
	Seq    int64  `json:"fork_seq,omitempty"`    // its last event the fork holds
	Native bool   `json:"fork_native,omitempty"`
	Thread string `json:"-"`
	Replay string `json:"-"`
}

// Settings choose how a session's turns run. "" leaves the provider's
// default; which values are valid depends on the provider and model.
type Settings struct {
	Model       string `json:"model"`
	Effort      string `json:"effort"`
	Personality string `json:"personality"`
}

const sessionColumns = `id, task_id, provider, thread_id, model, effort, personality,
	selected, created_at, coalesce(forked_from, 0), fork_seq, fork_native, fork_thread, replay`

// currentChat orders a task's chats so the current one is first.
const currentChat = ` ORDER BY selected DESC, id LIMIT 1`

func (session *Session) scan(row interface{ Scan(...any) error }) error {
	var created int64
	err := row.Scan(&session.ID, &session.TaskID, &session.Provider, &session.ThreadID,
		&session.Model, &session.Effort, &session.Personality,
		&session.Current, &created, &session.Fork.From, &session.Fork.Seq, &session.Fork.Native, &session.Fork.Thread, &session.Fork.Replay)
	session.CreatedAt = time.UnixMilli(created)
	return err
}

// Label describes where a forked chat came from, such as "forked from chat
// 2 at event 40 (native fork)"; "" if it is not a fork.
func (f Fork) Label() string {
	switch {
	case f.Seq == 0:
		return ""
	case f.Native:
		return fmt.Sprintf("forked from chat %d at event %d (native fork)", f.From, f.Seq)
	}
	return fmt.Sprintf("forked from chat %d at event %d (history replayed as text, not a native fork)", f.From, f.Seq)
}

// Event is one stored step of a session: a turn starting, a message, a
// command, a file change, an approval, a turn ending.
type Event struct {
	Seq    int64           `json:"seq"`
	TaskID int64           `json:"task_id"`
	TurnID int64           `json:"turn_id,omitempty"`
	Type   string          `json:"type"`
	At     time.Time       `json:"at"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// Approval is a request from the agent to act outside its sandbox.
type Approval struct {
	ID        int64     `json:"id"`
	TaskID    int64     `json:"task_id"`
	TaskTitle string    `json:"task_title"`
	TurnID    int64     `json:"turn_id"`
	Kind      string    `json:"kind"`   // command or file_change
	Detail    string    `json:"detail"` // the command, or the files to change
	Cwd       string    `json:"cwd,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

// Session returns the task's current chat, creating its first with provider
// if it has none.
func (s *Store) Session(taskID int64, provider string, now time.Time) (Session, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback()
	if err := requireTask(tx, taskID); err != nil {
		return Session{}, err
	}
	if _, err := tx.Exec(`INSERT INTO sessions (task_id, provider, created_at)
		SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM sessions WHERE task_id = ?)`, taskID, provider, ms(now), taskID); err != nil {
		return Session{}, err
	}
	var session Session
	if err := session.scan(tx.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE task_id = ?`+currentChat, taskID)); err != nil {
		return Session{}, err
	}
	return session, tx.Commit()
}

// Chat returns the task's chat with id; ErrNotFound if the task has none.
func (s *Store) Chat(taskID, id int64) (Session, error) {
	var session Session
	err := session.scan(s.db.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE id = ? AND task_id = ?`, id, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return session, ErrNotFound
	}
	return session, err
}

// ChatInfo is a chat with a summary of its turns.
type ChatInfo struct {
	Session
	Turns    int       `json:"turns"`
	Running  bool      `json:"running"`            // its latest turn is recorded as running
	ActiveAt time.Time `json:"active_at,omitzero"` // its latest turn's start
}

// Chats returns the task's chats, oldest first.
func (s *Store) Chats(taskID int64) ([]ChatInfo, error) {
	rows, err := s.db.Query(`SELECT `+sessionColumns+`,
			(SELECT count(*) FROM turns WHERE session_id = sessions.id),
			coalesce((SELECT state = 'running' FROM turns WHERE session_id = sessions.id ORDER BY id DESC LIMIT 1), 0),
			coalesce((SELECT max(started_at) FROM turns WHERE session_id = sessions.id), 0)
		FROM sessions WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	chats := []ChatInfo{}
	for rows.Next() {
		var c ChatInfo
		var active int64
		if err := c.scan(withMore{rows, []any{&c.Turns, &c.Running, &active}}); err != nil {
			return nil, err
		}
		if active != 0 {
			c.ActiveAt = time.UnixMilli(active)
		}
		chats = append(chats, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Without a selection, the first chat is current.
	if len(chats) > 0 && !slices.ContainsFunc(chats, func(c ChatInfo) bool { return c.Current }) {
		chats[0].Current = true
	}
	return chats, nil
}

// withMore scans the columns after a session's into more.
type withMore struct {
	row  interface{ Scan(...any) error }
	more []any
}

func (w withMore) Scan(dest ...any) error { return w.row.Scan(append(dest, w.more...)...) }

// AddChat adds a chat to the task with provider and settings, forked as
// fork says (the zero Fork for a new conversation), and makes it current.
func (s *Store) AddChat(taskID int64, provider string, settings Settings, fork Fork, now time.Time) (Session, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback()
	if err := requireTask(tx, taskID); err != nil {
		return Session{}, err
	}
	var from any
	if fork.From != 0 {
		from = fork.From
	}
	if _, err := tx.Exec(`UPDATE sessions SET selected = 0 WHERE task_id = ?`, taskID); err != nil {
		return Session{}, err
	}
	result, err := tx.Exec(`INSERT INTO sessions (task_id, provider, model, effort, personality, created_at,
			selected, forked_from, fork_seq, fork_native, fork_thread, replay)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?)`,
		taskID, provider, settings.Model, settings.Effort, settings.Personality, ms(now),
		from, fork.Seq, fork.Native, fork.Thread, fork.Replay)
	if err != nil {
		return Session{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Session{}, err
	}
	var session Session
	if err := session.scan(tx.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE id = ?`, id)); err != nil {
		return Session{}, err
	}
	return session, tx.Commit()
}

// SelectChat makes the task's chat with id its current one.
func (s *Store) SelectChat(taskID, id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	err = tx.QueryRow(`SELECT 1 FROM sessions WHERE id = ? AND task_id = ?`, id, taskID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET selected = 0 WHERE task_id = ? AND id <> ?`, taskID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET selected = 1 WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// LastEvent returns the sequence of the session's latest event, or 0.
func (s *Store) LastEvent(sessionID int64) (int64, error) {
	var seq int64
	err := s.db.QueryRow(`SELECT coalesce(max(seq), 0) FROM events WHERE session_id = ?`, sessionID).Scan(&seq)
	return seq, err
}

// EventsThrough returns the session's events up to and including sequence
// through, oldest first.
func (s *Store) EventsThrough(sessionID, through int64) ([]Event, error) {
	return s.events(sessionID, 0, through)
}

// SetThread records the provider's conversation id for a session.
func (s *Store) SetThread(sessionID int64, threadID string) error {
	_, err := s.db.Exec(`UPDATE sessions SET thread_id = ? WHERE id = ?`, threadID, sessionID)
	return err
}

// SetSettings records how a session's next turns run.
func (s *Store) SetSettings(sessionID int64, settings Settings) error {
	_, err := s.db.Exec(`UPDATE sessions SET model = ?, effort = ?, personality = ? WHERE id = ?`,
		settings.Model, settings.Effort, settings.Personality, sessionID)
	return err
}

// StartTurn records a running turn.
func (s *Store) StartTurn(sessionID int64, prompt string, now time.Time) (int64, error) {
	result, err := s.db.Exec(`INSERT INTO turns (session_id, prompt, state, started_at) VALUES (?, ?, 'running', ?)`,
		sessionID, prompt, ms(now))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// SetTurnCodexID records the provider's id for a turn.
func (s *Store) SetTurnCodexID(turnID int64, codexID string) error {
	_, err := s.db.Exec(`UPDATE turns SET codex_id = ? WHERE id = ?`, codexID, turnID)
	return err
}

// EndTurn records how a running turn ended.
func (s *Store) EndTurn(turnID int64, state, message string, now time.Time) error {
	result, err := s.db.Exec(`UPDATE turns SET state = ?, error = ?, ended_at = ? WHERE id = ? AND state = 'running'`,
		state, message, ms(now), turnID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// AddEvent stores an event and returns its sequence number.
func (s *Store) AddEvent(sessionID, turnID int64, typ string, data []byte, now time.Time) (int64, error) {
	var turn any
	if turnID != 0 {
		turn = turnID
	}
	result, err := s.db.Exec(`INSERT INTO events (session_id, turn_id, type, data, at) VALUES (?, ?, ?, ?, ?)`,
		sessionID, turn, typ, string(data), ms(now))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// Events returns a session's events after sequence after, oldest first.
func (s *Store) Events(sessionID, after int64) ([]Event, error) {
	return s.events(sessionID, after, math.MaxInt64)
}

func (s *Store) events(sessionID, after, through int64) ([]Event, error) {
	rows, err := s.db.Query(`SELECT e.seq, s.task_id, coalesce(e.turn_id, 0), e.type, e.at, e.data
		FROM events e JOIN sessions s ON s.id = e.session_id
		WHERE e.session_id = ? AND e.seq > ? AND e.seq <= ? ORDER BY e.seq`, sessionID, after, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var e Event
		var at int64
		var data string
		if err := rows.Scan(&e.Seq, &e.TaskID, &e.TurnID, &e.Type, &at, &data); err != nil {
			return nil, err
		}
		e.At, e.Data = time.UnixMilli(at), json.RawMessage(data)
		events = append(events, e)
	}
	return events, rows.Err()
}

// LatestTurnStart returns the sequence just before the session's latest
// turn's first event, or 0 if it has none.
func (s *Store) LatestTurnStart(sessionID int64) (int64, error) {
	var seq int64
	err := s.db.QueryRow(`SELECT coalesce(min(seq) - 1, 0) FROM events
		WHERE turn_id = (SELECT max(id) FROM turns WHERE session_id = ?)`, sessionID).Scan(&seq)
	return seq, err
}

// AddApproval records a pending approval for a running turn.
func (s *Store) AddApproval(turnID int64, kind, detail, cwd, reason string, now time.Time) (int64, error) {
	result, err := s.db.Exec(`INSERT INTO approvals (turn_id, kind, detail, cwd, reason, state, created_at)
		VALUES (?, ?, ?, ?, ?, 'pending', ?)`, turnID, kind, detail, cwd, reason, ms(now))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

const approvalQuery = `SELECT a.id, s.task_id, t.title, a.turn_id, a.kind, a.detail, a.cwd, a.reason, a.state, a.created_at
	FROM approvals a JOIN turns u ON u.id = a.turn_id JOIN sessions s ON s.id = u.session_id JOIN tasks t ON t.id = s.task_id`

func scanApproval(row interface{ Scan(...any) error }) (Approval, error) {
	var a Approval
	var created int64
	err := row.Scan(&a.ID, &a.TaskID, &a.TaskTitle, &a.TurnID, &a.Kind, &a.Detail, &a.Cwd, &a.Reason, &a.State, &created)
	a.CreatedAt = time.UnixMilli(created)
	return a, err
}

func (s *Store) Approval(id int64) (Approval, error) {
	a, err := scanApproval(s.db.QueryRow(approvalQuery+` WHERE a.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// PendingApprovals returns every pending approval, oldest first.
func (s *Store) PendingApprovals() ([]Approval, error) {
	rows, err := s.db.Query(approvalQuery + ` WHERE a.state = 'pending' ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var approvals []Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		approvals = append(approvals, a)
	}
	return approvals, rows.Err()
}

// DecideApproval moves a pending approval to state; ErrConflict if it is no
// longer pending.
func (s *Store) DecideApproval(id int64, state string, now time.Time) error {
	result, err := s.db.Exec(`UPDATE approvals SET state = ?, decided_at = ? WHERE id = ? AND state = 'pending'`,
		state, ms(now), id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// RecoverTurns marks turns left running by a previous supervisor as lost and
// their pending approvals as expired, recording a turn.completed event for
// each. It returns how many turns were lost.
func (s *Store) RecoverTurns(now time.Time) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	const reason = "the supervisor stopped during this turn"
	data, _ := json.Marshal(map[string]string{"state": "lost", "error": reason})
	if _, err := tx.Exec(`INSERT INTO events (session_id, turn_id, type, data, at)
		SELECT session_id, id, 'turn.completed', ?, ? FROM turns WHERE state = 'running'`, string(data), ms(now)); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE approvals SET state = 'expired', decided_at = ?
		WHERE state = 'pending' AND turn_id IN (SELECT id FROM turns WHERE state = 'running')`, ms(now)); err != nil {
		return 0, err
	}
	result, err := tx.Exec(`UPDATE turns SET state = 'lost', error = ?, ended_at = ? WHERE state = 'running'`, reason, ms(now))
	if err != nil {
		return 0, err
	}
	n, _ := result.RowsAffected()
	return int(n), tx.Commit()
}

// TaskSession returns the task's current chat, if it has one.
func (s *Store) TaskSession(taskID int64) (Session, bool, error) {
	var session Session
	err := session.scan(s.db.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE task_id = ?`+currentChat, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return session, false, nil
	}
	return session, err == nil, err
}
