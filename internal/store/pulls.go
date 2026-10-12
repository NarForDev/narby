package store

import (
	"database/sql"
	"errors"
	"time"
)

// TaskPull is the pull request opened from a task's branch.
type TaskPull struct {
	Number    int       `json:"number"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
}

// SetTaskPull records the task's pull request, replacing any earlier one.
func (s *Store) SetTaskPull(taskID int64, pr TaskPull) error {
	_, err := s.db.Exec(`INSERT INTO task_pulls (task_id, number, url, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (task_id) DO UPDATE SET number = excluded.number, url = excluded.url, created_at = excluded.created_at`,
		taskID, pr.Number, pr.URL, ms(pr.CreatedAt))
	return err
}

// TaskPull returns the task's pull request; ok is false if none is recorded.
func (s *Store) TaskPull(taskID int64) (pr TaskPull, ok bool, err error) {
	var created int64
	err = s.db.QueryRow(`SELECT number, url, created_at FROM task_pulls WHERE task_id = ?`, taskID).Scan(&pr.Number, &pr.URL, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskPull{}, false, nil
	}
	pr.CreatedAt = time.UnixMilli(created)
	return pr, err == nil, err
}
