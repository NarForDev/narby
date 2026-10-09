package store

// Attention is what may need a task's user: how its latest turn went, the
// latest ended turn they have seen, and the checks whose latest run failed.
type Attention struct {
	TaskID       int64    `json:"task_id"`
	TurnID       int64    `json:"turn_id"` // the latest turn; 0 if none
	TurnState    string   `json:"turn_state,omitempty"`
	TurnError    string   `json:"turn_error,omitempty"`
	SeenTurn     int64    `json:"seen_turn"`
	FailedChecks []string `json:"failed_checks,omitempty"`
}

// Attention returns the attention state of each task with a turn or a
// failed check, ordered by task id.
func (s *Store) Attention() ([]Attention, error) {
	byTask := map[int64]*Attention{}
	var order []int64
	get := func(task int64) *Attention {
		if a, ok := byTask[task]; ok {
			return a
		}
		byTask[task] = &Attention{TaskID: task}
		order = append(order, task)
		return byTask[task]
	}
	rows, err := s.db.Query(`SELECT s.task_id, t.id, t.state, t.error, coalesce(v.turn_id, 0)
		FROM sessions s
		JOIN turns t ON t.id = (SELECT max(id) FROM turns WHERE session_id = s.id)
		LEFT JOIN task_views v ON v.task_id = s.task_id
		ORDER BY s.task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var task int64
		var a Attention
		if err := rows.Scan(&task, &a.TurnID, &a.TurnState, &a.TurnError, &a.SeenTurn); err != nil {
			return nil, err
		}
		a.TaskID = task
		*get(task) = a
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	rows, err = s.db.Query(`SELECT r.task_id, c.name
		FROM check_runs r JOIN checks c ON c.id = r.check_id
		WHERE r.id IN (SELECT max(id) FROM check_runs GROUP BY task_id, check_id) AND r.state <> 'passed'
		ORDER BY r.task_id, c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var task int64
		var name string
		if err := rows.Scan(&task, &name); err != nil {
			return nil, err
		}
		a := get(task)
		a.FailedChecks = append(a.FailedChecks, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Attention, 0, len(order))
	for _, task := range order {
		out = append(out, *byTask[task])
	}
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
