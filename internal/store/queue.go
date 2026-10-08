package store

import "time"

// Queued is a message waiting to start a task's next turn.
type Queued struct {
	ID     int64  `json:"id"`
	TaskID int64  `json:"task_id"`
	Text   string `json:"text"`
}

// Enqueue adds a message to the end of a task's queue.
func (s *Store) Enqueue(taskID int64, text string, now time.Time) (Queued, error) {
	result, err := s.db.Exec(`INSERT INTO queued_messages (task_id, text, created_at) VALUES (?, ?, ?)`, taskID, text, ms(now))
	if err != nil {
		return Queued{}, err
	}
	id, err := result.LastInsertId()
	return Queued{ID: id, TaskID: taskID, Text: text}, err
}

// Queue returns a task's queued messages, oldest first.
func (s *Store) Queue(taskID int64) ([]Queued, error) {
	rows, err := s.db.Query(`SELECT id, task_id, text FROM queued_messages WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	queue := []Queued{}
	for rows.Next() {
		var q Queued
		if err := rows.Scan(&q.ID, &q.TaskID, &q.Text); err != nil {
			return nil, err
		}
		queue = append(queue, q)
	}
	return queue, rows.Err()
}

// Dequeue removes one queued message.
func (s *Store) Dequeue(id int64) error {
	_, err := s.db.Exec(`DELETE FROM queued_messages WHERE id = ?`, id)
	return err
}

// ClearQueue removes a task's queued messages and returns how many there were.
func (s *Store) ClearQueue(taskID int64) (int64, error) {
	result, err := s.db.Exec(`DELETE FROM queued_messages WHERE task_id = ?`, taskID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// QueueCounts returns how many messages each task has queued.
func (s *Store) QueueCounts() (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT task_id, count(*) FROM queued_messages GROUP BY task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[int64]int{}
	for rows.Next() {
		var task int64
		var n int
		if err := rows.Scan(&task, &n); err != nil {
			return nil, err
		}
		counts[task] = n
	}
	return counts, rows.Err()
}
