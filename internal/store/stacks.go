package store

import (
	"database/sql"
	"errors"
)

// StackParent returns the task taskID is stacked on; ok is false if none.
func (s *Store) StackParent(taskID int64) (parent int64, ok bool, err error) {
	err = s.db.QueryRow(`SELECT parent_id FROM task_stacks WHERE task_id = ?`, taskID).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return parent, err == nil, err
}

// StackChildren returns the tasks stacked directly on taskID, by id.
func (s *Store) StackChildren(taskID int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT task_id FROM task_stacks WHERE parent_id = ? ORDER BY task_id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var children []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		children = append(children, id)
	}
	return children, rows.Err()
}

// SetStackParent stacks taskID on parent, or unstacks it if parent is 0.
// The caller checks that this makes no cycle.
func (s *Store) SetStackParent(taskID, parent int64) error {
	if parent == 0 {
		_, err := s.db.Exec(`DELETE FROM task_stacks WHERE task_id = ?`, taskID)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO task_stacks (task_id, parent_id) VALUES (?, ?)
		ON CONFLICT (task_id) DO UPDATE SET parent_id = excluded.parent_id`, taskID, parent)
	return err
}

// ReplaceTaskBase records the branch a task is updated from, replacing any
// recorded one.
func (s *Store) ReplaceTaskBase(taskID int64, baseRef string) error {
	_, err := s.db.Exec(`INSERT INTO task_sources (task_id, base_ref) VALUES (?, ?)
		ON CONFLICT (task_id) DO UPDATE SET base_ref = excluded.base_ref`, taskID, baseRef)
	return err
}
