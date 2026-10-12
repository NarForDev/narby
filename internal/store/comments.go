package store

import (
	"database/sql"
	"errors"
	"time"
)

// Comment is feedback on lines of a task's file, for its agent. The lines
// are identified by the revision they were read from: a commit, or the
// working tree on top of a commit.
type Comment struct {
	ID        int64      `json:"id"`
	TaskID    int64      `json:"task_id"`
	Path      string     `json:"path"` // relative to the worktree, slash-separated
	Start     int        `json:"line_start"`
	End       int        `json:"line_end"`
	Commit    string     `json:"commit"`   // the commit, or the worktree's HEAD when commented
	Worktree  bool       `json:"worktree"` // the lines were read from the working tree, not Commit
	Blob      string     `json:"blob"`     // the file's blob ID where the lines were read
	Lines     string     `json:"lines"`    // the lines commented on, newline-separated
	Body      string     `json:"body"`
	CreatedAt time.Time  `json:"created_at"`
	SentAt    *time.Time `json:"sent_at,omitempty"` // when it was sent to the agent
}

// AddComment records c, setting its ID; ErrNotFound if its task does not exist.
func (s *Store) AddComment(c Comment) (Comment, error) {
	result, err := s.db.Exec(`INSERT INTO comments (task_id, path, line_start, line_end, commit_id, worktree, blob, lines, body, created_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM tasks WHERE id = ?)`,
		c.TaskID, c.Path, c.Start, c.End, c.Commit, c.Worktree, c.Blob, c.Lines, c.Body, ms(c.CreatedAt), c.TaskID)
	if err != nil {
		return c, err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return c, ErrNotFound
	}
	c.ID, err = result.LastInsertId()
	return c, err
}

const commentColumns = `id, task_id, path, line_start, line_end, commit_id, worktree, blob, lines, body, created_at, sent_at`

func scanComment(row interface{ Scan(...any) error }) (Comment, error) {
	var c Comment
	var created int64
	var sent sql.NullInt64
	err := row.Scan(&c.ID, &c.TaskID, &c.Path, &c.Start, &c.End, &c.Commit, &c.Worktree, &c.Blob, &c.Lines, &c.Body, &created, &sent)
	c.CreatedAt = time.UnixMilli(created)
	if sent.Valid {
		at := time.UnixMilli(sent.Int64)
		c.SentAt = &at
	}
	return c, err
}

// Comments returns a task's comments, oldest first; only those not yet sent
// if pending.
func (s *Store) Comments(taskID int64, pending bool) ([]Comment, error) {
	query := `SELECT ` + commentColumns + ` FROM comments WHERE task_id = ?`
	if pending {
		query += ` AND sent_at IS NULL`
	}
	rows, err := s.db.Query(query+` ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	comments := []Comment{}
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

// Comment returns one comment.
func (s *Store) Comment(id int64) (Comment, error) {
	c, err := scanComment(s.db.QueryRow(`SELECT `+commentColumns+` FROM comments WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// RemoveComment deletes a comment.
func (s *Store) RemoveComment(id int64) error {
	result, err := s.db.Exec(`DELETE FROM comments WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkCommentsSent records that the comments were sent. A comment already
// sent keeps its time.
func (s *Store) MarkCommentsSent(ids []int64, at time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE comments SET sent_at = ? WHERE id = ? AND sent_at IS NULL`, ms(at), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
