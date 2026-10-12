package store

import (
	"slices"
	"time"
)

// Attention is what the home screen shows about a task beyond the task
// itself: its provider, how its latest turn went and when, the latest ended
// turn the user has seen, and its checks' latest runs.
type Attention struct {
	TaskID       int64     `json:"task_id"`
	Provider     string    `json:"provider,omitempty"`
	TurnID       int64     `json:"turn_id"` // the latest turn; 0 if none
	TurnState    string    `json:"turn_state,omitempty"`
	TurnError    string    `json:"turn_error,omitempty"`
	ActiveAt     time.Time `json:"active_at,omitzero"` // the latest turn's end, or start while it runs
	SeenTurn     int64     `json:"seen_turn"`
	PassedChecks int       `json:"passed_checks"`
	FailedChecks []string  `json:"failed_checks,omitempty"`
	// GitHubUnseen counts pull request changes the poller recorded that the
	// user has not seen; GitHubLatest summarises the newest.
	GitHubUnseen int    `json:"github_unseen,omitempty"`
	GitHubLatest string `json:"github_latest,omitempty"`
}

// Attention returns the attention state of each task with a session, a
// check run or an unseen GitHub event, ordered by task id.
func (s *Store) Attention() ([]Attention, error) {
	byTask := map[int64]*Attention{}
	get := func(task int64) *Attention {
		if byTask[task] == nil {
			byTask[task] = &Attention{TaskID: task}
		}
		return byTask[task]
	}
	rows, err := s.db.Query(`SELECT s.task_id, s.provider, coalesce(t.id, 0), coalesce(t.state, ''), coalesce(t.error, ''),
			coalesce(t.ended_at, t.started_at, 0), coalesce(v.turn_id, 0)
		FROM sessions s
		LEFT JOIN turns t ON t.id = (SELECT max(id) FROM turns WHERE session_id = s.id)
		LEFT JOIN task_views v ON v.task_id = s.task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Attention
		var active int64
		if err := rows.Scan(&a.TaskID, &a.Provider, &a.TurnID, &a.TurnState, &a.TurnError, &active, &a.SeenTurn); err != nil {
			return nil, err
		}
		if active != 0 {
			a.ActiveAt = time.UnixMilli(active)
		}
		// A task with several chats shows the latest turn of any.
		if cur := get(a.TaskID); cur.Provider == "" || a.TurnID > cur.TurnID {
			*cur = a
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	rows, err = s.db.Query(`SELECT r.task_id, c.name, r.state
		FROM check_runs r JOIN checks c ON c.id = r.check_id
		WHERE r.id IN (SELECT max(id) FROM check_runs GROUP BY task_id, check_id)
		ORDER BY c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var task int64
		var name, state string
		if err := rows.Scan(&task, &name, &state); err != nil {
			return nil, err
		}
		a := get(task)
		if state == "passed" {
			a.PassedChecks++
		} else {
			a.FailedChecks = append(a.FailedChecks, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	rows, err = s.db.Query(`SELECT task_id, count(*), (SELECT summary FROM github_events l WHERE l.task_id = e.task_id AND l.seen = 0 ORDER BY l.id DESC LIMIT 1)
		FROM github_events e WHERE e.seen = 0 GROUP BY e.task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var task int64
		var n int
		var latest string
		if err := rows.Scan(&task, &n, &latest); err != nil {
			return nil, err
		}
		a := get(task)
		a.GitHubUnseen, a.GitHubLatest = n, latest
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Attention, 0, len(byTask))
	for _, a := range byTask {
		out = append(out, *a)
	}
	slices.SortFunc(out, func(a, b Attention) int { return int(a.TaskID - b.TaskID) })
	return out, nil
}

// SeeTurn records that the user has seen the task's latest ended turn.
// A running turn is not seen until it ends.
func (s *Store) SeeTurn(taskID int64) error {
	_, err := s.db.Exec(`INSERT INTO task_views (task_id, turn_id)
		SELECT s.task_id, t.id FROM sessions s JOIN turns t ON t.session_id = s.id
		WHERE s.task_id = ? AND t.state <> 'running'
		ORDER BY t.id DESC LIMIT 1
		ON CONFLICT (task_id) DO UPDATE SET turn_id = excluded.turn_id`, taskID)
	return err
}
