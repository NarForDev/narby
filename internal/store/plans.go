package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// Plan is a task's plan mode: the plan its agent proposed and whether the
// user approved it.
type Plan struct {
	TaskID int64 `json:"task_id"`
	// State is "planning" (turns are read-only and propose a plan),
	// "approved" (the next turn is given the plan to carry out) or "done"
	// (a turn was given it).
	State string `json:"state"`
	// Text is the plan: while planning, what the latest completed plan-mode
	// turn proposed ("" if none has); once approved, the plan approved.
	Text string `json:"text"`
	// ID identifies Text (see PlanID): approving names the plan the user read.
	ID         string     `json:"id"`
	StartedAt  time.Time  `json:"started_at"`
	ApprovedAt *time.Time `json:"approved_at"`
}

// StartPlan puts the task in plan mode with no plan yet, replacing any
// earlier plan.
func (s *Store) StartPlan(taskID int64, now time.Time) (Plan, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Plan{}, err
	}
	defer tx.Rollback()
	if err := requireTask(tx, taskID); err != nil {
		return Plan{}, err
	}
	if _, err := tx.Exec(`INSERT INTO plans (task_id, state, text, started_at) VALUES (?, 'planning', '', ?)
		ON CONFLICT (task_id) DO UPDATE SET state = 'planning', text = '', started_at = excluded.started_at, approved_at = NULL`,
		taskID, ms(now)); err != nil {
		return Plan{}, err
	}
	if err := tx.Commit(); err != nil {
		return Plan{}, err
	}
	return s.Plan(taskID)
}

// Plan returns the task's plan; ErrNotFound if it has none.
func (s *Store) Plan(taskID int64) (Plan, error) {
	p := Plan{TaskID: taskID}
	var started int64
	var approved sql.NullInt64
	err := s.db.QueryRow(`SELECT state, text, started_at, approved_at FROM plans WHERE task_id = ?`, taskID).
		Scan(&p.State, &p.Text, &started, &approved)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	p.StartedAt = time.UnixMilli(started)
	if approved.Valid {
		t := time.UnixMilli(approved.Int64)
		p.ApprovedAt = &t
	}
	if p.State == "planning" {
		p.Text, err = s.proposedPlan(taskID, started)
	}
	p.ID = PlanID(p.Text)
	return p, err
}

// proposedPlan is what the task's latest completed plan-mode turn since
// started proposed: its last plan event (Claude Code offers a plan apart
// from its messages), or else its last message.
func (s *Store) proposedPlan(taskID, started int64) (string, error) {
	var text string
	err := s.db.QueryRow(`SELECT coalesce(json_extract(p.data, '$.text'), '')
		FROM turns t JOIN sessions s ON s.id = t.session_id
		JOIN events e ON e.turn_id = t.id AND e.type = 'turn.started'
		JOIN events p ON p.turn_id = t.id AND p.type IN ('plan', 'message')
		WHERE s.task_id = ? AND t.state = 'completed' AND t.started_at >= ?
			AND coalesce(json_extract(e.data, '$.plan'), 0)
		ORDER BY t.id DESC, p.type = 'plan' DESC, p.seq DESC LIMIT 1`, taskID, started).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return text, err
}

// PlanID identifies a plan's text: "p" and the start of its SHA-256, or ""
// for no text. The prefix keeps it from reading as a task id.
func PlanID(text string) string {
	if text == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(text))
	return "p" + hex.EncodeToString(sum[:6])
}

// ApprovePlan approves the plan the task proposed in plan mode, which ends
// plan mode. id must be the PlanID of that plan, as the user saw it:
// ErrConflict if it differs (a newer plan was proposed), or the task is not
// in plan mode with a plan proposed.
func (s *Store) ApprovePlan(taskID int64, id string, now time.Time) (Plan, error) {
	p, err := s.Plan(taskID)
	if err != nil {
		return p, err
	}
	if p.State != "planning" || p.Text == "" || p.ID != id {
		return p, ErrConflict
	}
	result, err := s.db.Exec(`UPDATE plans SET state = 'approved', text = ?, approved_at = ?
		WHERE task_id = ? AND state = 'planning' AND started_at = ?`, p.Text, ms(now), taskID, ms(p.StartedAt))
	if err != nil {
		return p, err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return p, ErrConflict // changed meanwhile
	}
	return s.Plan(taskID)
}

// FinishPlan records that a turn was given the approved plan; ErrConflict
// if it is not approved.
func (s *Store) FinishPlan(taskID int64) error {
	result, err := s.db.Exec(`UPDATE plans SET state = 'done' WHERE task_id = ? AND state = 'approved'`, taskID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// RemovePlan deletes the task's plan, which ends plan mode; ErrNotFound if
// it has none.
func (s *Store) RemovePlan(taskID int64) error {
	result, err := s.db.Exec(`DELETE FROM plans WHERE task_id = ?`, taskID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
