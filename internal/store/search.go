package store

import (
	"strings"
	"time"
)

// SearchFilter selects the events Search returns. Zero fields match any.
type SearchFilter struct {
	Text      string // at least three characters, matched anywhere, ignoring case
	ProjectID int64
	TaskID    int64
	Provider  string
	Since     time.Time
	Limit     int
}

// SearchHit is one event whose text matched, with a snippet around the match
// marked by « and ».
type SearchHit struct {
	Seq         int64     `json:"seq"`
	TaskID      int64     `json:"task_id"`
	TaskTitle   string    `json:"task_title"`
	ProjectID   int64     `json:"project_id"`
	ProjectName string    `json:"project_name"`
	Provider    string    `json:"provider"`
	TurnID      int64     `json:"turn_id,omitempty"`
	Type        string    `json:"type"`
	At          time.Time `json:"at"`
	Snippet     string    `json:"snippet"`
}

// Search returns the newest events whose text contains f.Text, at most
// f.Limit of them.
func (s *Store) Search(f SearchFilter) ([]SearchHit, error) {
	query := `SELECT e.seq, t.id, t.title, p.id, p.name, s.provider, coalesce(e.turn_id, 0), e.type, e.at,
			snippet(event_text, 0, '«', '»', '…', 24)
		FROM event_text JOIN events e ON e.seq = event_text.rowid
		JOIN sessions s ON s.id = e.session_id JOIN tasks t ON t.id = s.task_id JOIN projects p ON p.id = t.project_id
		WHERE event_text MATCH ?`
	// A quoted phrase matches the text literally; quotes inside are doubled.
	args := []any{`"` + strings.ReplaceAll(f.Text, `"`, `""`) + `"`}
	if f.ProjectID != 0 {
		query += ` AND p.id = ?`
		args = append(args, f.ProjectID)
	}
	if f.TaskID != 0 {
		query += ` AND t.id = ?`
		args = append(args, f.TaskID)
	}
	if f.Provider != "" {
		query += ` AND s.provider = ?`
		args = append(args, f.Provider)
	}
	if !f.Since.IsZero() {
		query += ` AND e.at >= ?`
		args = append(args, ms(f.Since))
	}
	query += ` ORDER BY e.seq DESC LIMIT ?`
	args = append(args, f.Limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := []SearchHit{}
	for rows.Next() {
		var h SearchHit
		var at int64
		if err := rows.Scan(&h.Seq, &h.TaskID, &h.TaskTitle, &h.ProjectID, &h.ProjectName, &h.Provider, &h.TurnID, &h.Type, &at, &h.Snippet); err != nil {
			return nil, err
		}
		h.At = time.UnixMilli(at)
		hits = append(hits, h)
	}
	return hits, rows.Err()
}
