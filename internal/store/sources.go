package store

import (
	"database/sql"
	"errors"
)

// TaskSource is where a task came from and the branch it is updated from.
// Title and Body come from GitHub: untrusted text.
type TaskSource struct {
	Kind        string `json:"kind"`             // "branch", "pr", "issue", or "" for none
	Number      int    `json:"number,omitempty"` // the pull request or issue
	URL         string `json:"url,omitempty"`
	Title       string `json:"title,omitempty"`
	Body        string `json:"body,omitempty"`
	HeadRef     string `json:"head_ref,omitempty"`  // the branch, or the pull request's head branch
	StartRef    string `json:"start_ref,omitempty"` // what task start uses without --base
	BaseRef     string `json:"base_ref,omitempty"`  // the branch narby update merges from
	ContextSent bool   `json:"context_sent"`        // the title and body went to the agent
	FromFork    bool   `json:"from_fork,omitempty"` // the pull request's head is in a fork
}

// SetTaskSource records where a task came from, replacing any earlier record.
func (s *Store) SetTaskSource(taskID int64, src TaskSource) error {
	_, err := s.db.Exec(`INSERT INTO task_sources (task_id, kind, number, url, title, body, head_ref, start_ref, base_ref, context_sent, from_fork)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (task_id) DO UPDATE SET kind = excluded.kind, number = excluded.number, url = excluded.url,
			title = excluded.title, body = excluded.body, head_ref = excluded.head_ref, start_ref = excluded.start_ref,
			base_ref = excluded.base_ref, context_sent = excluded.context_sent,
			from_fork = excluded.from_fork`,
		taskID, src.Kind, src.Number, src.URL, src.Title, src.Body, src.HeadRef, src.StartRef, src.BaseRef, src.ContextSent, src.FromFork)
	return err
}

// TaskSource returns where a task came from; ok is false if nothing is recorded.
func (s *Store) TaskSource(taskID int64) (src TaskSource, ok bool, err error) {
	err = s.db.QueryRow(`SELECT kind, number, url, title, body, head_ref, start_ref, base_ref, context_sent, from_fork
		FROM task_sources WHERE task_id = ?`, taskID).
		Scan(&src.Kind, &src.Number, &src.URL, &src.Title, &src.Body, &src.HeadRef, &src.StartRef, &src.BaseRef, &src.ContextSent, &src.FromFork)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskSource{}, false, nil
	}
	return src, err == nil, err
}

// SetTaskBase records the branch a task is updated from, unless one is
// recorded already.
func (s *Store) SetTaskBase(taskID int64, baseRef string) error {
	_, err := s.db.Exec(`INSERT INTO task_sources (task_id, base_ref) VALUES (?, ?)
		ON CONFLICT (task_id) DO UPDATE SET base_ref = excluded.base_ref WHERE base_ref = ''`, taskID, baseRef)
	return err
}

// MarkSourceSent records that the task's source text went to its agent.
func (s *Store) MarkSourceSent(taskID int64) error {
	_, err := s.db.Exec(`UPDATE task_sources SET context_sent = 1 WHERE task_id = ?`, taskID)
	return err
}
