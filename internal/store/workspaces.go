package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

const workspaceColumns = `id, task_id, path, branch, base_commit, state, error`

func scanWorkspace(row interface{ Scan(...any) error }) (Workspace, error) {
	var w Workspace
	err := row.Scan(&w.ID, &w.TaskID, &w.Path, &w.Branch, &w.BaseCommit, &w.State, &w.Error)
	return w, err
}

// InsertWorkspace records the intent to create a workspace, before anything
// exists on disk. It fails with ErrConflict unless the task is in the backlog
// with no live workspace; the check and insert are one statement.
func (s *Store) InsertWorkspace(taskID int64, path, branch, base string, now time.Time) (int64, error) {
	result, err := s.db.Exec(`INSERT INTO workspaces (task_id, path, branch, base_commit, state, created_at, updated_at)
		SELECT ?, ?, ?, ?, 'creating', ?, ? WHERE EXISTS (SELECT 1 FROM tasks WHERE id = ? AND state = 'backlog')`,
		taskID, path, branch, base, ms(now), ms(now), taskID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return 0, ErrConflict
		}
		return 0, err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return 0, ErrConflict
	}
	return result.LastInsertId()
}

// LatestWorkspaces returns each task's most recent workspace, keyed by task.
func (s *Store) LatestWorkspaces() (map[int64]Workspace, error) {
	rows, err := s.db.Query(`SELECT ` + workspaceColumns + ` FROM workspaces
		WHERE id IN (SELECT max(id) FROM workspaces GROUP BY task_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	latest := map[int64]Workspace{}
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		latest[w.TaskID] = w
	}
	return latest, rows.Err()
}

// TaskUsedBranch reports whether any earlier workspace of the task used branch.
func (s *Store) TaskUsedBranch(taskID int64, branch string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM workspaces WHERE task_id = ? AND branch = ?`, taskID, branch).Scan(&n)
	return n > 0, err
}

// LatestWorkspace returns the task's most recent workspace in any state.
func (s *Store) LatestWorkspace(taskID int64) (Workspace, bool, error) {
	w, err := scanWorkspace(s.db.QueryRow(`SELECT `+workspaceColumns+` FROM workspaces WHERE task_id = ? ORDER BY id DESC LIMIT 1`, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, false, nil
	}
	return w, err == nil, err
}

// PendingWorkspaces returns workspaces whose create or remove was interrupted.
func (s *Store) PendingWorkspaces() ([]Workspace, error) {
	rows, err := s.db.Query(`SELECT ` + workspaceColumns + ` FROM workspaces WHERE state IN ('creating', 'removing') ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []Workspace
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		pending = append(pending, w)
	}
	return pending, rows.Err()
}

// SetWorkspaceState moves a workspace from one state to another.
func (s *Store) SetWorkspaceState(id int64, from, to, message string, now time.Time) error {
	result, err := s.db.Exec(`UPDATE workspaces SET state = ?, error = ?, updated_at = ? WHERE id = ? AND state = ?`,
		to, message, ms(now), id, from)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// WorkspaceReady marks a created workspace ready and its task active, together.
func (s *Store) WorkspaceReady(w Workspace, now time.Time) error {
	return s.workspaceAndTask(w, "creating", "ready", []string{"backlog"}, "active", now)
}

// WorkspaceRemoved marks a workspace removed and returns its active task to
// the backlog, together. A task already marked done stays done.
func (s *Store) WorkspaceRemoved(w Workspace, now time.Time) error {
	return s.workspaceAndTask(w, "removing", "removed", []string{"active"}, "backlog", now)
}

func (s *Store) workspaceAndTask(w Workspace, from, to string, taskFrom []string, taskTo string, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE workspaces SET state = ?, error = '', updated_at = ? WHERE id = ? AND state = ?`, to, ms(now), w.ID, from)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrConflict
	}
	if err := transition(tx, w.TaskID, taskFrom, taskTo, now); err != nil && !errors.Is(err, ErrConflict) {
		return err
	}
	return tx.Commit()
}
