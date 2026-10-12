package store

import (
	"database/sql"
	"errors"
	"time"
)

// AgentReview is an agent's read-only review of a task's changes as they
// were at one snapshot: the diff from Base to the worktree whose content
// Fingerprint identifies.
type AgentReview struct {
	ID          int64     `json:"id"`
	TaskID      int64     `json:"task_id"`
	Provider    string    `json:"provider"`
	Model       string    `json:"model,omitempty"`
	Base        string    `json:"base"`
	Head        string    `json:"head"`
	Fingerprint string    `json:"fingerprint"`
	State       string    `json:"state"` // completed, failed or interrupted
	Findings    string    `json:"findings"`
	Error       string    `json:"error,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	DurationMS  int64     `json:"duration_ms"`
}

// AddAgentReview records r, setting its ID.
func (s *Store) AddAgentReview(r AgentReview) (AgentReview, error) {
	result, err := s.db.Exec(`INSERT INTO agent_reviews
		(task_id, provider, model, base, head, fingerprint, state, findings, error, started_at, duration_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.TaskID, r.Provider, r.Model, r.Base, r.Head, r.Fingerprint, r.State, r.Findings, r.Error, ms(r.StartedAt), r.DurationMS)
	if err != nil {
		return r, err
	}
	r.ID, err = result.LastInsertId()
	return r, err
}

const agentReviewColumns = `id, task_id, provider, model, base, head, fingerprint, state, findings, error, started_at, duration_ms`

func scanAgentReview(row interface{ Scan(...any) error }) (AgentReview, error) {
	var r AgentReview
	var started int64
	err := row.Scan(&r.ID, &r.TaskID, &r.Provider, &r.Model, &r.Base, &r.Head, &r.Fingerprint, &r.State, &r.Findings, &r.Error, &started, &r.DurationMS)
	r.StartedAt = time.UnixMilli(started)
	return r, err
}

// AgentReviews returns a task's agent reviews, newest first.
func (s *Store) AgentReviews(taskID int64) ([]AgentReview, error) {
	rows, err := s.db.Query(`SELECT `+agentReviewColumns+` FROM agent_reviews WHERE task_id = ? ORDER BY id DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reviews := []AgentReview{}
	for rows.Next() {
		r, err := scanAgentReview(rows)
		if err != nil {
			return nil, err
		}
		reviews = append(reviews, r)
	}
	return reviews, rows.Err()
}

// AgentReview returns one agent review.
func (s *Store) AgentReview(id int64) (AgentReview, error) {
	r, err := scanAgentReview(s.db.QueryRow(`SELECT `+agentReviewColumns+` FROM agent_reviews WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}
