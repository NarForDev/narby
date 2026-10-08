package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Check is a named command that verifies a repository's tasks, such as its
// tests or build. Argv runs without a shell.
type Check struct {
	ID        int64    `json:"id"`
	ProjectID int64    `json:"repo_id"`
	Name      string   `json:"name"`
	Argv      []string `json:"argv"`
	TimeoutMS int64    `json:"timeout_ms"`
}

// CheckRun is the outcome of running a check in a task's worktree.
type CheckRun struct {
	ID          int64     `json:"id"`
	CheckID     int64     `json:"check_id"`
	CheckName   string    `json:"check_name"`
	TaskID      int64     `json:"task_id"`
	State       string    `json:"state"` // passed, failed, timed_out or error
	ExitCode    *int      `json:"exit_code"`
	Output      string    `json:"output"`
	Fingerprint string    `json:"fingerprint"`
	StartedAt   time.Time `json:"started_at"`
	DurationMS  int64     `json:"duration_ms"`
}

// AddCheck adds a check to a repository; ErrConflict if the name is taken.
func (s *Store) AddCheck(projectID int64, name string, argv []string, timeoutMS int64, now time.Time) (Check, error) {
	encoded, err := json.Marshal(argv)
	if err != nil {
		return Check{}, err
	}
	result, err := s.db.Exec(`INSERT INTO checks (project_id, name, argv, timeout_ms, created_at)
		SELECT ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM projects WHERE id = ?)`,
		projectID, name, string(encoded), timeoutMS, ms(now), projectID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Check{}, ErrConflict
		}
		return Check{}, err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return Check{}, ErrNotFound
	}
	id, err := result.LastInsertId()
	return Check{ID: id, ProjectID: projectID, Name: name, Argv: argv, TimeoutMS: timeoutMS}, err
}

const checkColumns = `id, project_id, name, argv, timeout_ms`

func scanCheck(row interface{ Scan(...any) error }) (Check, error) {
	var c Check
	var argv string
	if err := row.Scan(&c.ID, &c.ProjectID, &c.Name, &argv, &c.TimeoutMS); err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(argv), &c.Argv)
}

// Checks returns a repository's checks by name.
func (s *Store) Checks(projectID int64) ([]Check, error) {
	rows, err := s.db.Query(`SELECT `+checkColumns+` FROM checks WHERE project_id = ? ORDER BY name`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	checks := []Check{}
	for rows.Next() {
		c, err := scanCheck(rows)
		if err != nil {
			return nil, err
		}
		checks = append(checks, c)
	}
	return checks, rows.Err()
}

func (s *Store) Check(id int64) (Check, error) {
	c, err := scanCheck(s.db.QueryRow(`SELECT `+checkColumns+` FROM checks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// RemoveCheck deletes a check and its results.
func (s *Store) RemoveCheck(id int64) error {
	result, err := s.db.Exec(`DELETE FROM checks WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddCheckRun records a finished check run and returns its id.
func (s *Store) AddCheckRun(r CheckRun) (int64, error) {
	result, err := s.db.Exec(`INSERT INTO check_runs (check_id, task_id, state, exit_code, output, fingerprint, started_at, duration_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.CheckID, r.TaskID, r.State, r.ExitCode, r.Output, r.Fingerprint, ms(r.StartedAt), r.DurationMS)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// LatestCheckRuns returns the latest run of each check on a task, by check name.
func (s *Store) LatestCheckRuns(taskID int64) ([]CheckRun, error) {
	rows, err := s.db.Query(`SELECT r.id, r.check_id, c.name, r.task_id, r.state, r.exit_code, r.output, r.fingerprint, r.started_at, r.duration_ms
		FROM check_runs r JOIN checks c ON c.id = r.check_id
		WHERE r.id IN (SELECT max(id) FROM check_runs WHERE task_id = ? GROUP BY check_id)
		ORDER BY c.name`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []CheckRun{}
	for rows.Next() {
		var r CheckRun
		var started int64
		if err := rows.Scan(&r.ID, &r.CheckID, &r.CheckName, &r.TaskID, &r.State, &r.ExitCode, &r.Output, &r.Fingerprint, &started, &r.DurationMS); err != nil {
			return nil, err
		}
		r.StartedAt = time.UnixMilli(started)
		runs = append(runs, r)
	}
	return runs, rows.Err()
}
