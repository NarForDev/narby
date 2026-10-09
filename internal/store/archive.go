package store

import "time"

// ArchiveTask marks a task archived; ErrConflict if it already is.
func (s *Store) ArchiveTask(id int64, now time.Time) error {
	return s.setArchived(id, `archived_at = ?, updated_at = ? WHERE id = ? AND archived_at IS NULL`, ms(now), ms(now), id)
}

// RestoreTask clears a task's archived mark; ErrConflict if it has none.
func (s *Store) RestoreTask(id int64, now time.Time) error {
	return s.setArchived(id, `archived_at = NULL, updated_at = ? WHERE id = ? AND archived_at IS NOT NULL`, ms(now), id)
}

func (s *Store) setArchived(id int64, update string, args ...any) error {
	if _, err := s.Task(id); err != nil {
		return err
	}
	result, err := s.db.Exec(`UPDATE tasks SET `+update, args...)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}
