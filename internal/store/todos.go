package store

import (
	"database/sql"
	"errors"
	"time"
)

// Todo is an item to finish before a task's pull request is merged. An open
// blocking todo makes Narby's own merge refuse; it does not stop a merge made
// on GitHub or with gh directly.
type Todo struct {
	ID        int64      `json:"id"`
	TaskID    int64      `json:"task_id"`
	Text      string     `json:"text"`
	Blocking  bool       `json:"blocking"`
	DoneAt    *time.Time `json:"done_at,omitempty"` // nil while open
	CreatedAt time.Time  `json:"created_at"`
}

// AddTodo adds an open todo to a task.
func (s *Store) AddTodo(taskID int64, text string, blocking bool, now time.Time) (Todo, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Todo{}, err
	}
	defer tx.Rollback()
	if err := requireTask(tx, taskID); err != nil {
		return Todo{}, err
	}
	result, err := tx.Exec(`INSERT INTO task_todos (task_id, text, blocking, created_at) VALUES (?, ?, ?, ?)`, taskID, text, blocking, ms(now))
	if err != nil {
		return Todo{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Todo{}, err
	}
	return Todo{ID: id, TaskID: taskID, Text: text, Blocking: blocking, CreatedAt: time.UnixMilli(ms(now))}, tx.Commit()
}

// Todos lists a task's todos, oldest first.
func (s *Store) Todos(taskID int64) ([]Todo, error) {
	rows, err := s.db.Query(`SELECT id, task_id, text, blocking, done_at, created_at FROM task_todos WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	todos := []Todo{}
	for rows.Next() {
		t, err := scanTodo(rows)
		if err != nil {
			return nil, err
		}
		todos = append(todos, t)
	}
	return todos, rows.Err()
}

// TaskTodo returns one of a task's todos.
func (s *Store) TaskTodo(taskID, id int64) (Todo, error) {
	t, err := scanTodo(s.db.QueryRow(`SELECT id, task_id, text, blocking, done_at, created_at FROM task_todos WHERE task_id = ? AND id = ?`, taskID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Todo{}, ErrNotFound
	}
	return t, err
}

func scanTodo(row interface{ Scan(...any) error }) (Todo, error) {
	var t Todo
	var done sql.NullInt64
	var created int64
	if err := row.Scan(&t.ID, &t.TaskID, &t.Text, &t.Blocking, &done, &created); err != nil {
		return t, err
	}
	if done.Valid {
		at := time.UnixMilli(done.Int64)
		t.DoneAt = &at
	}
	t.CreatedAt = time.UnixMilli(created)
	return t, nil
}

// FinishTodo marks a task's todo done. Finishing a done todo changes nothing.
func (s *Store) FinishTodo(taskID, id int64, now time.Time) error {
	result, err := s.db.Exec(`UPDATE task_todos SET done_at = coalesce(done_at, ?) WHERE task_id = ? AND id = ?`, ms(now), taskID, id)
	return affected(result, err)
}

// RemoveTodo deletes a task's todo.
func (s *Store) RemoveTodo(taskID, id int64) error {
	result, err := s.db.Exec(`DELETE FROM task_todos WHERE task_id = ? AND id = ?`, taskID, id)
	return affected(result, err)
}

// affected reports ErrNotFound if a statement changed no row.
func affected(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
