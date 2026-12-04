// Package store owns Narby's SQLite database: opening, migrating, and the
// typed queries used by the supervisor. Only the supervisor opens it.
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"time"

	_ "modernc.org/sqlite"
)

// migrations are applied in order; PRAGMA user_version records how many ran.
// Never edit an applied migration; append a new one.
var migrations = []string{
	`CREATE TABLE supervisor_runs (
		id         INTEGER PRIMARY KEY,
		pid        INTEGER NOT NULL,
		version    TEXT    NOT NULL,
		started_at INTEGER NOT NULL,
		ended_at   INTEGER,
		crashed    INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE projects (
		id         INTEGER PRIMARY KEY AUTOINCREMENT, -- ids name worktree paths: never reuse
		name       TEXT    NOT NULL,
		root       TEXT    NOT NULL UNIQUE,
		created_at INTEGER NOT NULL
	);
	CREATE TABLE tasks (
		id         INTEGER PRIMARY KEY AUTOINCREMENT, -- ids name branches: never reuse
		project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		title      TEXT    NOT NULL,
		slug       TEXT    NOT NULL,
		state      TEXT    NOT NULL CHECK (state IN ('backlog', 'active', 'done')),
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE goals (
		task_id    INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
		objective  TEXT    NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE criteria (
		id       INTEGER PRIMARY KEY,
		task_id  INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		text     TEXT    NOT NULL,
		met      INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE progress (
		id      INTEGER PRIMARY KEY,
		task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		at      INTEGER NOT NULL,
		note    TEXT    NOT NULL
	);
	CREATE TABLE workspaces (
		id          INTEGER PRIMARY KEY,
		task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		path        TEXT    NOT NULL,
		branch      TEXT    NOT NULL,
		base_commit TEXT    NOT NULL,
		state       TEXT    NOT NULL CHECK (state IN ('creating', 'ready', 'removing', 'removed', 'failed')),
		error       TEXT    NOT NULL DEFAULT '',
		created_at  INTEGER NOT NULL,
		updated_at  INTEGER NOT NULL
	);
	CREATE UNIQUE INDEX one_live_workspace ON workspaces(task_id) WHERE state NOT IN ('removed', 'failed');`,
	`CREATE TABLE sessions (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id    INTEGER NOT NULL UNIQUE REFERENCES tasks(id) ON DELETE CASCADE,
		provider   TEXT    NOT NULL,
		thread_id  TEXT    NOT NULL DEFAULT '', -- the provider's conversation, once started
		created_at INTEGER NOT NULL
	);
	CREATE TABLE turns (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		codex_id   TEXT    NOT NULL DEFAULT '',
		prompt     TEXT    NOT NULL,
		state      TEXT    NOT NULL CHECK (state IN ('running', 'completed', 'interrupted', 'failed', 'lost')),
		error      TEXT    NOT NULL DEFAULT '',
		started_at INTEGER NOT NULL,
		ended_at   INTEGER
	);
	CREATE TABLE events (
		seq        INTEGER PRIMARY KEY AUTOINCREMENT, -- clients resume from a sequence: never reuse
		session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		turn_id    INTEGER REFERENCES turns(id) ON DELETE CASCADE,
		type       TEXT    NOT NULL,
		data       TEXT    NOT NULL,
		at         INTEGER NOT NULL
	);
	CREATE INDEX events_by_session ON events(session_id, seq);
	CREATE TABLE approvals (
		id         INTEGER PRIMARY KEY AUTOINCREMENT, -- users type these ids: never reuse
		turn_id    INTEGER NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
		kind       TEXT    NOT NULL CHECK (kind IN ('command', 'file_change')),
		detail     TEXT    NOT NULL,
		cwd        TEXT    NOT NULL DEFAULT '',
		reason     TEXT    NOT NULL DEFAULT '',
		state      TEXT    NOT NULL CHECK (state IN ('pending', 'accepted', 'declined', 'cancelled', 'expired')),
		created_at INTEGER NOT NULL,
		decided_at INTEGER
	);`,
	`CREATE TABLE checks (
		id         INTEGER PRIMARY KEY AUTOINCREMENT, -- users type these ids: never reuse
		project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		name       TEXT    NOT NULL,
		argv       TEXT    NOT NULL, -- JSON array; run without a shell
		timeout_ms INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		UNIQUE (project_id, name)
	);
	CREATE TABLE check_runs (
		id          INTEGER PRIMARY KEY,
		check_id    INTEGER NOT NULL REFERENCES checks(id) ON DELETE CASCADE,
		task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		state       TEXT    NOT NULL CHECK (state IN ('passed', 'failed', 'timed_out', 'error')),
		exit_code   INTEGER,
		output      TEXT    NOT NULL, -- the end of stdout and stderr
		fingerprint TEXT    NOT NULL, -- the worktree it ran against
		started_at  INTEGER NOT NULL,
		duration_ms INTEGER NOT NULL
	);
	CREATE INDEX check_runs_by_task ON check_runs(task_id, check_id, id);`,
	`CREATE TABLE queued_messages (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		text       TEXT    NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX queued_by_task ON queued_messages(task_id, id);`,
	// event_text indexes the readable text of each event for chat search. The
	// trigram tokenizer matches any substring of three or more characters.
	`CREATE VIEW event_bodies AS SELECT seq, CASE type
		WHEN 'turn.started'    THEN json_extract(data, '$.prompt')
		WHEN 'command.started' THEN json_extract(data, '$.command')
		WHEN 'command'         THEN json_extract(data, '$.output')
		WHEN 'approval'        THEN trim(json_extract(data, '$.detail') || ' ' || coalesce(json_extract(data, '$.reason'), ''))
		WHEN 'item'            THEN json_extract(data, '$.detail')
		WHEN 'error'           THEN json_extract(data, '$.message')
		WHEN 'turn.completed'  THEN json_extract(data, '$.error')
		ELSE json_extract(data, '$.text') -- message, reasoning, steer, queued, notice
	END AS body FROM events;
	CREATE VIRTUAL TABLE event_text USING fts5(body, tokenize = 'trigram');
	INSERT INTO event_text (rowid, body) SELECT seq, body FROM event_bodies WHERE body <> '';
	CREATE TRIGGER event_text_add AFTER INSERT ON events BEGIN
		INSERT INTO event_text (rowid, body) SELECT seq, body FROM event_bodies WHERE seq = new.seq AND body <> '';
	END;
	CREATE TRIGGER event_text_remove AFTER DELETE ON events BEGIN
		DELETE FROM event_text WHERE rowid = old.seq;
	END;`,
	`CREATE TABLE snippets (
		id         INTEGER PRIMARY KEY,
		name       TEXT    NOT NULL UNIQUE,
		body       TEXT    NOT NULL,
		created_at INTEGER NOT NULL
	);`,
	`ALTER TABLE tasks ADD COLUMN archived_at INTEGER; -- NULL unless archived`,
	`CREATE TABLE task_views (
		task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
		turn_id INTEGER NOT NULL -- the latest ended turn the user has seen
	);`,
	`ALTER TABLE tasks ADD COLUMN description TEXT NOT NULL DEFAULT '';
	ALTER TABLE tasks ADD COLUMN priority INTEGER NOT NULL DEFAULT 0; -- 0 none to 4 urgent
	CREATE TABLE task_labels (
		task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		label   TEXT    NOT NULL,
		PRIMARY KEY (task_id, label)
	);
	CREATE TABLE task_dependencies (
		task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		depends_on INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		PRIMARY KEY (task_id, depends_on)
	);`,
	`CREATE TABLE reviewed_files (
		task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		path        TEXT    NOT NULL, -- relative to the worktree, slash-separated
		blob        TEXT    NOT NULL, -- blob ID of the content reviewed; '' if deleted
		reviewed_at INTEGER NOT NULL,
		PRIMARY KEY (task_id, path)
	);`,
	`ALTER TABLE sessions ADD COLUMN model TEXT NOT NULL DEFAULT ''; -- '' is the provider's default
	ALTER TABLE sessions ADD COLUMN effort TEXT NOT NULL DEFAULT '';
	ALTER TABLE sessions ADD COLUMN personality TEXT NOT NULL DEFAULT '';`,
	`CREATE TABLE presets (
		id          INTEGER PRIMARY KEY,
		name        TEXT    NOT NULL UNIQUE,
		provider    TEXT    NOT NULL,
		model       TEXT    NOT NULL DEFAULT '', -- '' is the provider's default
		effort      TEXT    NOT NULL DEFAULT '',
		personality TEXT    NOT NULL DEFAULT '',
		description TEXT    NOT NULL DEFAULT ''
	);`,
	`CREATE TABLE comments (
		id         INTEGER PRIMARY KEY AUTOINCREMENT, -- users type these ids: never reuse
		task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		path       TEXT    NOT NULL, -- relative to the worktree, slash-separated
		line_start INTEGER NOT NULL,
		line_end   INTEGER NOT NULL,
		commit_id  TEXT    NOT NULL, -- the commit the lines are from, or the worktree's HEAD then
		worktree   INTEGER NOT NULL, -- 1 if the lines are from the working tree on top of commit_id
		blob       TEXT    NOT NULL, -- the file's blob ID there
		lines      TEXT    NOT NULL, -- the lines commented on, as they were there
		body       TEXT    NOT NULL,
		created_at INTEGER NOT NULL,
		sent_at    INTEGER -- NULL until sent to the agent
	);
	CREATE INDEX comments_by_task ON comments(task_id, id);`,
	`CREATE TABLE agent_reviews (
		id          INTEGER PRIMARY KEY AUTOINCREMENT, -- users type these ids: never reuse
		task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		provider    TEXT    NOT NULL,
		model       TEXT    NOT NULL DEFAULT '', -- '' is the provider's default
		base        TEXT    NOT NULL, -- the commit the reviewed diff starts from
		head        TEXT    NOT NULL, -- the worktree's HEAD when it was reviewed
		fingerprint TEXT    NOT NULL, -- the worktree content reviewed; see git.Fingerprint
		state       TEXT    NOT NULL CHECK (state IN ('completed', 'failed', 'interrupted')),
		findings    TEXT    NOT NULL,
		error       TEXT    NOT NULL DEFAULT '',
		started_at  INTEGER NOT NULL,
		duration_ms INTEGER NOT NULL
	);
	CREATE INDEX agent_reviews_by_task ON agent_reviews(task_id, id);`,
	`CREATE TABLE plans (
		task_id     INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
		state       TEXT    NOT NULL CHECK (state IN ('planning', 'approved', 'done')),
		text        TEXT    NOT NULL DEFAULT '', -- the plan approved; while planning, the latest plan turn's
		started_at  INTEGER NOT NULL,
		approved_at INTEGER
	);`,
	`CREATE TABLE personalities (
		name         TEXT    PRIMARY KEY,
		instructions TEXT    NOT NULL,
		created_at   INTEGER NOT NULL
	);`,
	// A task may have several chats (sessions). This rebuilds sessions
	// without UNIQUE (task_id), keeping every id so turns and events stay
	// attached; an existing session becomes its task's first chat.
	`CREATE TABLE sessions_new (
		id          INTEGER PRIMARY KEY AUTOINCREMENT, -- users type these chat ids: never reuse
		task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		provider    TEXT    NOT NULL,
		thread_id   TEXT    NOT NULL DEFAULT '',
		created_at  INTEGER NOT NULL,
		model       TEXT    NOT NULL DEFAULT '',
		effort      TEXT    NOT NULL DEFAULT '',
		personality TEXT    NOT NULL DEFAULT '',
		selected    INTEGER NOT NULL DEFAULT 0, -- the chat the task's commands address; else its first
		forked_from INTEGER REFERENCES sessions(id) ON DELETE SET NULL,
		fork_seq    INTEGER NOT NULL DEFAULT 0,  -- the last event of forked_from the fork holds
		fork_native INTEGER NOT NULL DEFAULT 0,  -- 1: the provider copies the conversation itself
		fork_thread TEXT    NOT NULL DEFAULT '', -- forked_from's thread, copied at the first turn
		replay      TEXT    NOT NULL DEFAULT ''  -- earlier conversation sent before the first prompt
	);
	INSERT INTO sqlite_sequence (name, seq) SELECT 'sessions_new', seq FROM sqlite_sequence WHERE name = 'sessions';
	INSERT INTO sessions_new (id, task_id, provider, thread_id, created_at, model, effort, personality)
		SELECT id, task_id, provider, thread_id, created_at, model, effort, personality FROM sessions;
	DROP TABLE sessions;
	ALTER TABLE sessions_new RENAME TO sessions;
	CREATE INDEX sessions_by_task ON sessions(task_id, id);
	CREATE UNIQUE INDEX one_current_chat ON sessions(task_id) WHERE selected;`,
	`CREATE TABLE task_sources (
		task_id      INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
		kind         TEXT    NOT NULL DEFAULT '', -- 'branch', 'pr', 'issue', or '' for none
		number       INTEGER NOT NULL DEFAULT 0,  -- the pull request or issue
		url          TEXT    NOT NULL DEFAULT '',
		title        TEXT    NOT NULL DEFAULT '', -- from GitHub: untrusted
		body         TEXT    NOT NULL DEFAULT '', -- from GitHub: untrusted
		head_ref     TEXT    NOT NULL DEFAULT '', -- the branch, or the pull request's head branch
		start_ref    TEXT    NOT NULL DEFAULT '', -- what task start uses without --base
		base_ref     TEXT    NOT NULL DEFAULT '', -- the branch narby update merges from
		context_sent INTEGER NOT NULL DEFAULT 0   -- the title and body went to the agent
	);`,
	`ALTER TABLE task_sources ADD COLUMN from_fork INTEGER NOT NULL DEFAULT 0; -- the pull request's head is in a fork`,
	`CREATE TABLE task_pulls (
		task_id    INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
		number     INTEGER NOT NULL, -- the pull request opened from the task's branch
		url        TEXT    NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);`,
	`CREATE TABLE task_todos (
		id         INTEGER PRIMARY KEY,
		task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		text       TEXT    NOT NULL,
		blocking   INTEGER NOT NULL DEFAULT 1, -- an open blocking todo stops Narby's merge
		done_at    INTEGER,                    -- NULL while open
		created_at INTEGER NOT NULL
	);
	CREATE TABLE task_stacks (
		task_id   INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
		parent_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE -- the task whose branch this one builds on
	);
	CREATE TABLE github_watches (
		project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
		interval_s INTEGER NOT NULL
	);
	CREATE TABLE github_seen (
		task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		key     TEXT    NOT NULL, -- 'pr', 'state', 'review', 'checks', or 'item:<GitHub id>' for a comment or review
		value   TEXT    NOT NULL,
		PRIMARY KEY (task_id, key)
	);
	CREATE TABLE github_events (
		id      INTEGER PRIMARY KEY,
		task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		kind    TEXT    NOT NULL, -- 'pr', 'state', 'review', 'checks', 'comment'
		summary TEXT    NOT NULL, -- written by Narby; no GitHub-authored text except logins
		url     TEXT    NOT NULL DEFAULT '',
		at      INTEGER NOT NULL,
		seen    INTEGER NOT NULL DEFAULT 0
	);`,
	`CREATE TABLE memories (
		id         INTEGER PRIMARY KEY,
		project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		task_id    INTEGER REFERENCES tasks(id) ON DELETE SET NULL, -- the task whose agent wrote it; NULL if the user did
		source     TEXT    NOT NULL, -- 'user', or the provider whose agent wrote it
		text       TEXT    NOT NULL,
		created_at INTEGER NOT NULL
	);`,
	`CREATE TABLE task_leads ( -- tasks whose approved plans may delegate work to child tasks
		task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE
	);
	CREATE TABLE delegations (
		task_id  INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE, -- the child task
		lead_id  INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		plan_id  TEXT    NOT NULL,            -- the approved plan that delegated it
		prompt   TEXT    NOT NULL,            -- its first message
		state    TEXT    NOT NULL,            -- 'waiting', 'running', or how it ended: 'completed', 'failed', 'interrupted', 'lost', 'error'
		result   TEXT    NOT NULL DEFAULT '', -- its agent's last message, or why it could not run
		reported INTEGER NOT NULL DEFAULT 0   -- the result was given to the lead
	);`,
}

type Store struct {
	db *sql.DB
}

// Open opens or creates the database, verifies it, and applies pending
// migrations after backing up an existing database to path+".bak".
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // single writer; the supervisor is the only client
	s := &Store{db: db}
	if err := s.init(path); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) init(path string) error {
	var check string
	if err := s.db.QueryRow(`PRAGMA quick_check`).Scan(&check); err != nil {
		return fmt.Errorf("check database: %w", err)
	}
	if check != "ok" {
		return fmt.Errorf("database %s failed integrity check: %s", path, check)
	}
	var applied int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&applied); err != nil {
		return err
	}
	if applied > len(migrations) {
		return fmt.Errorf("database schema %d is newer than this narby build (%d)", applied, len(migrations))
	}
	if applied > 0 && applied < len(migrations) {
		backup := path + ".bak"
		if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := s.db.Exec(`VACUUM INTO ?`, backup); err != nil {
			return fmt.Errorf("back up database before migration: %w", err)
		}
	}
	if applied == len(migrations) {
		return nil
	}
	// Foreign keys are off while migrating, as SQLite requires to rebuild a
	// table that others reference (dropping it would otherwise delete their
	// rows); each migration is checked against them before it commits.
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		conn.Close()
		return err
	}
	err = s.migrate(ctx, conn, applied)
	if fkErr := foreignKeysOn(ctx, conn); fkErr != nil {
		// Never hand the connection back without foreign keys.
		conn.Raw(func(any) error { return driver.ErrBadConn })
		err = errors.Join(err, fkErr)
	}
	conn.Close()
	return err
}

// foreignKeysOn turns foreign keys back on for conn and checks they are.
func foreignKeysOn(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		return fmt.Errorf("turn foreign keys back on: %w", err)
	}
	var on int
	if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&on); err != nil {
		return fmt.Errorf("check foreign keys: %w", err)
	}
	if on != 1 {
		return errors.New("foreign keys did not turn back on after migrating")
	}
	return nil
}

// migrate applies the migrations after the first applied on conn.
func (s *Store) migrate(ctx context.Context, conn *sql.Conn, applied int) error {
	for i := applied; i < len(migrations); i++ {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if err := foreignKeysHold(tx); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// foreignKeysHold fails if a row references a row that does not exist.
func foreignKeysHold(tx *sql.Tx) error {
	rows, err := tx.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fk int64
		if err := rows.Scan(&table, &rowid, &parent, &fk); err != nil {
			return err
		}
		return fmt.Errorf("a %s row references a missing %s row", table, parent)
	}
	return rows.Err()
}

func (s *Store) Close() error { return s.db.Close() }

// StartRun records a new supervisor run. Any earlier run without an end time
// cannot still be alive (the caller holds the instance lock), so it is marked
// crashed in the same transaction.
func (s *Store) StartRun(pid int, version string, now time.Time) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE supervisor_runs SET ended_at = ?, crashed = 1 WHERE ended_at IS NULL`, now.UnixMilli()); err != nil {
		return 0, err
	}
	result, err := tx.Exec(`INSERT INTO supervisor_runs (pid, version, started_at) VALUES (?, ?, ?)`, pid, version, now.UnixMilli())
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// EndRun marks a run as cleanly finished.
func (s *Store) EndRun(id int64, now time.Time) error {
	_, err := s.db.Exec(`UPDATE supervisor_runs SET ended_at = ? WHERE id = ?`, now.UnixMilli(), id)
	return err
}

// LastCrash returns the start time of the most recent crashed run, if any.
func (s *Store) LastCrash() (time.Time, bool, error) {
	var ms int64
	err := s.db.QueryRow(`SELECT started_at FROM supervisor_runs WHERE crashed = 1 ORDER BY id DESC LIMIT 1`).Scan(&ms)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return time.UnixMilli(ms), true, nil
}
