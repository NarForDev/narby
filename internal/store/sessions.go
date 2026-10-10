package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Session is a task's conversation with a provider.
type Session struct {
	ID       int64  `json:"id"`
	TaskID   int64  `json:"task_id"`
	Provider string `json:"provider"`
	ThreadID string `json:"thread_id"`
	Settings
}

// Settings choose how a session's turns run. "" leaves the provider's
// default; which values are valid depends on the provider and model.
type Settings struct {
	Model       string `json:"model"`
	Effort      string `json:"effort"`
	Personality string `json:"personality"`
}

const sessionColumns = `id, task_id, provider, thread_id, model, effort, personality`

func (session *Session) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&session.ID, &session.TaskID, &session.Provider, &session.ThreadID,
		&session.Model, &session.Effort, &session.Personality)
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

// Session returns the task's session with provider, creating it if needed.
func (s *Store) Session(taskID int64, provider string, now time.Time) (Session, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback()
	if err := requireTask(tx, taskID); err != nil {
		return Session{}, err
	}
	if _, err := tx.Exec(`INSERT INTO sessions (task_id, provider, created_at) VALUES (?, ?, ?)
		ON CONFLICT (task_id) DO NOTHING`, taskID, provider, ms(now)); err != nil {
		return Session{}, err
	}
	var session Session
	if err := session.scan(tx.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE task_id = ?`, taskID)); err != nil {
		return Session{}, err
	}
	return session, tx.Commit()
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
	rows, err := s.db.Query(`SELECT e.seq, s.task_id, coalesce(e.turn_id, 0), e.type, e.at, e.data
		FROM events e JOIN sessions s ON s.id = e.session_id
		WHERE e.session_id = ? AND e.seq > ? ORDER BY e.seq`, sessionID, after)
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

// TaskSession returns the task's session, if it has one.
func (s *Store) TaskSession(taskID int64) (Session, bool, error) {
	var session Session
	err := session.scan(s.db.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE task_id = ?`, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return session, false, nil
	}
	return session, err == nil, err
}
