package store

import (
	"fmt"
	"time"
)

// TaskEdit changes a task's backlog fields. Nil fields are left as they are.
type TaskEdit struct {
	Title        *string
	Description  *string
	Priority     *int
	AddLabels    []string
	RemoveLabels []string
	AddDeps      []int64
	RemoveDeps   []int64
}

// EditTask applies e in one transaction. A dependency must be another
// existing task and must not depend on this one, directly or not
// (ErrConflict).
func (s *Store) EditTask(id int64, e TaskEdit, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireTask(tx, id); err != nil {
		return err
	}
	exec := func(query string, args ...any) {
		if err == nil {
			_, err = tx.Exec(query, args...)
		}
	}
	if e.Title != nil {
		exec(`UPDATE tasks SET title = ? WHERE id = ?`, *e.Title, id)
	}
	if e.Description != nil {
		exec(`UPDATE tasks SET description = ? WHERE id = ?`, *e.Description, id)
	}
	if e.Priority != nil {
		exec(`UPDATE tasks SET priority = ? WHERE id = ?`, *e.Priority, id)
	}
	for _, l := range e.RemoveLabels {
		exec(`DELETE FROM task_labels WHERE task_id = ? AND label = ?`, id, l)
	}
	for _, l := range e.AddLabels {
		exec(`INSERT INTO task_labels (task_id, label) VALUES (?, ?) ON CONFLICT DO NOTHING`, id, l)
	}
	for _, d := range e.RemoveDeps {
		exec(`DELETE FROM task_dependencies WHERE task_id = ? AND depends_on = ?`, id, d)
	}
	exec(`UPDATE tasks SET updated_at = ? WHERE id = ?`, ms(now), id)
	if err != nil {
		return err
	}
	for _, d := range e.AddDeps {
		if d == id {
			return fmt.Errorf("task %d cannot depend on itself: %w", id, ErrConflict)
		}
		if err := requireTask(tx, d); err != nil {
			return fmt.Errorf("task %d: %w", d, err)
		}
		var cycle int
		// Does d already depend on id, through any chain?
		if err := tx.QueryRow(`WITH RECURSIVE reach(id) AS (
				SELECT ? UNION SELECT depends_on FROM task_dependencies JOIN reach ON task_id = reach.id)
			SELECT count(*) FROM reach WHERE id = ?`, d, id).Scan(&cycle); err != nil {
			return err
		}
		if cycle > 0 {
			return fmt.Errorf("task %d already depends on task %d: %w", d, id, ErrConflict)
		}
		if _, err := tx.Exec(`INSERT INTO task_dependencies (task_id, depends_on) VALUES (?, ?) ON CONFLICT DO NOTHING`, id, d); err != nil {
			return err
		}
	}
	return tx.Commit()
}
