package store

import (
	"time"
)

// GitHubWatch is a repository whose task pull requests the supervisor polls.
type GitHubWatch struct {
	ProjectID int64         `json:"repo_id"`
	Interval  time.Duration `json:"-"`
}

// GitHubEvent is a change the poller saw on a task's pull request. Summary
// is written by Narby; the only GitHub-authored text in it is a login.
type GitHubEvent struct {
	ID      int64     `json:"id"`
	TaskID  int64     `json:"task_id"`
	Kind    string    `json:"kind"` // pr, state, review, checks or comment
	Summary string    `json:"summary"`
	URL     string    `json:"url,omitempty"`
	At      time.Time `json:"at"`
	Seen    bool      `json:"seen"`
}

// SetGitHubWatch starts or changes polling for a repository.
func (s *Store) SetGitHubWatch(projectID int64, interval time.Duration) error {
	_, err := s.db.Exec(`INSERT INTO github_watches (project_id, interval_s) VALUES (?, ?)
		ON CONFLICT (project_id) DO UPDATE SET interval_s = excluded.interval_s`, projectID, int64(interval/time.Second))
	return err
}

// RemoveGitHubWatch stops polling for a repository.
func (s *Store) RemoveGitHubWatch(projectID int64) error {
	_, err := s.db.Exec(`DELETE FROM github_watches WHERE project_id = ?`, projectID)
	return err
}

// GitHubWatches lists the polled repositories.
func (s *Store) GitHubWatches() ([]GitHubWatch, error) {
	rows, err := s.db.Query(`SELECT project_id, interval_s FROM github_watches ORDER BY project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	watches := []GitHubWatch{}
	for rows.Next() {
		var w GitHubWatch
		var seconds int64
		if err := rows.Scan(&w.ProjectID, &seconds); err != nil {
			return nil, err
		}
		w.Interval = time.Duration(seconds) * time.Second
		watches = append(watches, w)
	}
	return watches, rows.Err()
}

// GitHubSeen returns what the poller last saw of a task's pull request.
func (s *Store) GitHubSeen(taskID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM github_seen WHERE task_id = ?`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		seen[k] = v
	}
	return seen, rows.Err()
}

// RecordGitHubPoll stores what a poll saw of a task's pull request and the
// events it found, together, so a crash cannot record one without the other.
// A seen value of "" deletes the key.
func (s *Store) RecordGitHubPoll(taskID int64, seen map[string]string, events []GitHubEvent, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range seen {
		if v == "" {
			_, err = tx.Exec(`DELETE FROM github_seen WHERE task_id = ? AND key = ?`, taskID, k)
		} else {
			_, err = tx.Exec(`INSERT INTO github_seen (task_id, key, value) VALUES (?, ?, ?)
				ON CONFLICT (task_id, key) DO UPDATE SET value = excluded.value`, taskID, k, v)
		}
		if err != nil {
			return err
		}
	}
	for _, e := range events {
		if _, err := tx.Exec(`INSERT INTO github_events (task_id, kind, summary, url, at) VALUES (?, ?, ?, ?, ?)`,
			taskID, e.Kind, e.Summary, e.URL, ms(now)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GitHubEvents lists a task's events, newest first, at most limit.
func (s *Store) GitHubEvents(taskID int64, limit int) ([]GitHubEvent, error) {
	rows, err := s.db.Query(`SELECT id, task_id, kind, summary, url, at, seen FROM github_events
		WHERE task_id = ? ORDER BY id DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []GitHubEvent{}
	for rows.Next() {
		var e GitHubEvent
		var at int64
		if err := rows.Scan(&e.ID, &e.TaskID, &e.Kind, &e.Summary, &e.URL, &at, &e.Seen); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at)
		events = append(events, e)
	}
	return events, rows.Err()
}

// SeeGitHubEvents marks a task's events seen.
func (s *Store) SeeGitHubEvents(taskID int64) error {
	_, err := s.db.Exec(`UPDATE github_events SET seen = 1 WHERE task_id = ? AND seen = 0`, taskID)
	return err
}
