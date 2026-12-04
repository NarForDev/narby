package store

import (
	"database/sql"
	"time"
)

// Memory is a note kept for a repository's agents: something the user or an
// agent decided or found that later turns, in any task or provider, should
// know.
type Memory struct {
	ID        int64     `json:"id"`
	ProjectID int64     `json:"project_id"`
	TaskID    int64     `json:"task_id,omitempty"` // the task whose agent wrote it; 0 if the user did
	Source    string    `json:"source"`            // "user", or the provider whose agent wrote it
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

// AddMemory stores a note for the project; taskID is 0 for the user's own.
func (s *Store) AddMemory(projectID, taskID int64, source, text string, now time.Time) (Memory, error) {
	task := sql.NullInt64{Int64: taskID, Valid: taskID != 0}
	result, err := s.db.Exec(`INSERT INTO memories (project_id, task_id, source, text, created_at) VALUES (?, ?, ?, ?, ?)`,
		projectID, task, source, text, ms(now))
	if err != nil {
		return Memory{}, err
	}
	id, err := result.LastInsertId()
	return Memory{ID: id, ProjectID: projectID, TaskID: taskID, Source: source, Text: text, CreatedAt: time.UnixMilli(ms(now))}, err
}

// Memories returns the project's notes containing query, ignoring case
// ("" matches all), newest first, at most limit of them.
func (s *Store) Memories(projectID int64, query string, limit int) ([]Memory, error) {
	rows, err := s.db.Query(`SELECT id, project_id, coalesce(task_id, 0), source, text, created_at FROM memories
		WHERE project_id = ? AND instr(lower(text), lower(?)) > 0 ORDER BY id DESC LIMIT ?`, projectID, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Memory{}
	for rows.Next() {
		var m Memory
		var created int64
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.TaskID, &m.Source, &m.Text, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = time.UnixMilli(created)
		out = append(out, m)
	}
	return out, rows.Err()
}

// RemoveMemory deletes the project's note id; ErrNotFound if it has none.
func (s *Store) RemoveMemory(projectID, id int64) error {
	result, err := s.db.Exec(`DELETE FROM memories WHERE project_id = ? AND id = ?`, projectID, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}
