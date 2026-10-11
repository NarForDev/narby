package store

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

var (
	ErrNotFound = errors.New("not found")
	// ErrConflict means the record is not in the state the change requires.
	ErrConflict = errors.New("conflicting state")
)

type Project struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Root      string    `json:"root"`
	CreatedAt time.Time `json:"created_at"`
}

type Task struct {
	ID          int64      `json:"id"`
	ProjectID   int64      `json:"project_id"`
	ProjectName string     `json:"project_name"`
	ProjectRoot string     `json:"project_root"`
	Title       string     `json:"title"`
	Slug        string     `json:"slug"`
	State       string     `json:"state"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ArchivedAt  *time.Time `json:"archived_at,omitempty"`
	Description string     `json:"description"`
	Priority    int        `json:"priority"` // 0 none, 1 low, 2 medium, 3 high, 4 urgent
	Labels      []string   `json:"labels"`
	DependsOn   []int64    `json:"depends_on"` // tasks to finish first
}

type Criterion struct {
	Text string `json:"text"`
	Met  bool   `json:"met"`
}

type Goal struct {
	Objective string      `json:"objective"`
	Criteria  []Criterion `json:"criteria"`
}

type Note struct {
	At   time.Time `json:"at"`
	Note string    `json:"note"`
}

type Workspace struct {
	ID         int64  `json:"id"`
	TaskID     int64  `json:"task_id"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	BaseCommit string `json:"base_commit"`
	State      string `json:"state"`
	Error      string `json:"error,omitempty"`
}

func ms(t time.Time) int64 { return t.UnixMilli() }

// AddProject registers a repository root. The root must be unique.
func (s *Store) AddProject(name, root string, now time.Time) (Project, error) {
	result, err := s.db.Exec(`INSERT INTO projects (name, root, created_at) VALUES (?, ?, ?)`, name, root, ms(now))
	if err != nil {
		return Project{}, err
	}
	id, err := result.LastInsertId()
	return Project{ID: id, Name: name, Root: root, CreatedAt: time.UnixMilli(ms(now))}, err
}

func (s *Store) Projects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT id, name, root, created_at FROM projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []Project{}
	for rows.Next() {
		var p Project
		var created int64
		if err := rows.Scan(&p.ID, &p.Name, &p.Root, &created); err != nil {
			return nil, err
		}
		p.CreatedAt = time.UnixMilli(created)
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

func (s *Store) Project(id int64) (Project, error) {
	var p Project
	var created int64
	err := s.db.QueryRow(`SELECT id, name, root, created_at FROM projects WHERE id = ?`, id).Scan(&p.ID, &p.Name, &p.Root, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	p.CreatedAt = time.UnixMilli(created)
	return p, err
}

// RemoveProject unregisters a project and deletes its tasks. It refuses while
// any of its tasks has a live workspace. It never touches the repository.
// It returns the deleted tasks' sessions, whose providers may keep data.
func (s *Store) RemoveProject(id int64) (deletedTasks int64, sessions []Session, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	var live int
	if err := tx.QueryRow(`SELECT count(*) FROM workspaces w JOIN tasks t ON t.id = w.task_id
		WHERE t.project_id = ? AND w.state NOT IN ('removed', 'failed')`, id).Scan(&live); err != nil {
		return 0, nil, err
	}
	if live > 0 {
		return 0, nil, ErrConflict
	}
	if err := tx.QueryRow(`SELECT count(*) FROM tasks WHERE project_id = ?`, id).Scan(&deletedTasks); err != nil {
		return 0, nil, err
	}
	rows, err := tx.Query(`SELECT `+sessionColumns+` FROM sessions
		WHERE task_id IN (SELECT id FROM tasks WHERE project_id = ?)`, id)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var session Session
		if err := session.scan(rows); err != nil {
			return 0, nil, err
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	rows.Close()
	result, err := tx.Exec(`DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		return 0, nil, err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return 0, nil, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return deletedTasks, sessions, nil
}

// CreateTask adds a backlog task with an optional goal.
func (s *Store) CreateTask(projectID int64, title, slug string, goal Goal, now time.Time) (int64, error) {
	return s.CreateTaskWithSession(projectID, title, slug, goal, "", Settings{}, now)
}

// CreateTaskWithSession adds a backlog task and, unless provider is "", its
// session with provider and settings, all or nothing.
func (s *Store) CreateTaskWithSession(projectID int64, title, slug string, goal Goal, provider string, settings Settings, now time.Time) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO tasks (project_id, title, slug, state, created_at, updated_at)
		VALUES (?, ?, ?, 'backlog', ?, ?)`, projectID, title, slug, ms(now), ms(now))
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := setGoal(tx, id, goal, now); err != nil {
		return 0, err
	}
	if provider != "" {
		if _, err := tx.Exec(`INSERT INTO sessions (task_id, provider, model, effort, personality, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, provider, settings.Model, settings.Effort, settings.Personality, ms(now)); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// SetGoal replaces a task's objective and criteria.
func (s *Store) SetGoal(taskID int64, goal Goal, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireTask(tx, taskID); err != nil {
		return err
	}
	if err := setGoal(tx, taskID, goal, now); err != nil {
		return err
	}
	return tx.Commit()
}

func setGoal(tx *sql.Tx, taskID int64, goal Goal, now time.Time) error {
	if _, err := tx.Exec(`DELETE FROM goals WHERE task_id = ?`, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM criteria WHERE task_id = ?`, taskID); err != nil {
		return err
	}
	if goal.Objective != "" {
		if _, err := tx.Exec(`INSERT INTO goals (task_id, objective, updated_at) VALUES (?, ?, ?)`, taskID, goal.Objective, ms(now)); err != nil {
			return err
		}
	}
	for i, c := range goal.Criteria {
		if _, err := tx.Exec(`INSERT INTO criteria (task_id, position, text, met) VALUES (?, ?, ?, ?)`, taskID, i, c.Text, c.Met); err != nil {
			return err
		}
	}
	return nil
}

func requireTask(tx *sql.Tx, taskID int64) error {
	var one int
	err := tx.QueryRow(`SELECT 1 FROM tasks WHERE id = ?`, taskID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// AddProgress appends a note to a task's progress log.
func (s *Store) AddProgress(taskID int64, note string, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireTask(tx, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO progress (task_id, at, note) VALUES (?, ?, ?)`, taskID, ms(now), note); err != nil {
		return err
	}
	return tx.Commit()
}

// FinishTask marks a backlog or active task done. Its workspace is kept. It
// refuses while the task's workspace is being created or removed.
func (s *Store) FinishTask(id int64, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireTask(tx, id); err != nil {
		return err
	}
	var busy int
	if err := tx.QueryRow(`SELECT count(*) FROM workspaces WHERE task_id = ? AND state IN ('creating', 'removing')`, id).Scan(&busy); err != nil {
		return err
	}
	if busy > 0 {
		return ErrConflict
	}
	if err := transition(tx, id, []string{"backlog", "active"}, "done", now); err != nil {
		return err
	}
	return tx.Commit()
}

// transition moves a task to state `to` only if it is currently in one of `from`.
func transition(tx *sql.Tx, id int64, from []string, to string, now time.Time) error {
	query := `UPDATE tasks SET state = ?, updated_at = ? WHERE id = ? AND state IN (?` + strings.Repeat(",?", len(from)-1) + `)`
	args := []any{to, ms(now), id}
	for _, state := range from {
		args = append(args, state)
	}
	result, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

const taskColumns = `t.id, t.project_id, p.name, p.root, t.title, t.slug, t.state, t.created_at, t.updated_at, t.archived_at,
	t.description, t.priority,
	coalesce((SELECT group_concat(label, ',' ORDER BY label) FROM task_labels WHERE task_id = t.id), ''),
	coalesce((SELECT group_concat(depends_on, ',' ORDER BY depends_on) FROM task_dependencies WHERE task_id = t.id), '')`

func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var created, updated int64
	var archived sql.NullInt64
	var labels, deps string
	err := row.Scan(&t.ID, &t.ProjectID, &t.ProjectName, &t.ProjectRoot, &t.Title, &t.Slug, &t.State, &created, &updated, &archived,
		&t.Description, &t.Priority, &labels, &deps)
	t.CreatedAt, t.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	t.Labels, t.DependsOn = []string{}, []int64{}
	if labels != "" {
		t.Labels = strings.Split(labels, ",")
	}
	for _, d := range strings.Split(deps, ",") {
		if id, err := strconv.ParseInt(d, 10, 64); err == nil {
			t.DependsOn = append(t.DependsOn, id)
		}
	}
	if archived.Valid {
		at := time.UnixMilli(archived.Int64)
		t.ArchivedAt = &at
	}
	return t, err
}

func (s *Store) Task(id int64) (Task, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskColumns+` FROM tasks t JOIN projects p ON p.id = t.project_id WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	return t, err
}

func (s *Store) Tasks() ([]Task, error) {
	rows, err := s.db.Query(`SELECT ` + taskColumns + ` FROM tasks t JOIN projects p ON p.id = t.project_id ORDER BY t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func (s *Store) Goal(taskID int64) (Goal, error) {
	goal := Goal{Criteria: []Criterion{}}
	err := s.db.QueryRow(`SELECT objective FROM goals WHERE task_id = ?`, taskID).Scan(&goal.Objective)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Goal{}, err
	}
	rows, err := s.db.Query(`SELECT text, met FROM criteria WHERE task_id = ? ORDER BY position`, taskID)
	if err != nil {
		return Goal{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Criterion
		if err := rows.Scan(&c.Text, &c.Met); err != nil {
			return Goal{}, err
		}
		goal.Criteria = append(goal.Criteria, c)
	}
	return goal, rows.Err()
}

func (s *Store) Progress(taskID int64) ([]Note, error) {
	rows, err := s.db.Query(`SELECT at, note FROM progress WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	notes := []Note{}
	for rows.Next() {
		var n Note
		var at int64
		if err := rows.Scan(&at, &n.Note); err != nil {
			return nil, err
		}
		n.At = time.UnixMilli(at)
		notes = append(notes, n)
	}
	return notes, rows.Err()
}
