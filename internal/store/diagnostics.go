package store

import "time"

// Schema reports the database's migration level and the newest this build
// knows; they differ only while a migration is pending or failed.
func (s *Store) Schema() (version, latest int, err error) {
	err = s.db.QueryRow(`PRAGMA user_version`).Scan(&version)
	return version, len(migrations), err
}

// RunningTurn is an agent turn recorded as running.
type RunningTurn struct {
	TurnID    int64     `json:"turn_id"`
	TaskID    int64     `json:"task_id"`
	Provider  string    `json:"provider"`
	StartedAt time.Time `json:"started_at"`
}

// RunningTurns lists turns recorded as running, oldest first.
func (s *Store) RunningTurns() ([]RunningTurn, error) {
	rows, err := s.db.Query(`SELECT t.id, s.task_id, s.provider, t.started_at
		FROM turns t JOIN sessions s ON s.id = t.session_id
		WHERE t.state = 'running' ORDER BY t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	turns := []RunningTurn{}
	for rows.Next() {
		var t RunningTurn
		var started int64
		if err := rows.Scan(&t.TurnID, &t.TaskID, &t.Provider, &started); err != nil {
			return nil, err
		}
		t.StartedAt = time.UnixMilli(started)
		turns = append(turns, t)
	}
	return turns, rows.Err()
}
