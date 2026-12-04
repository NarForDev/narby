package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSearchMatchesEventTextWithFilters(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, taskID := newTask(t, s)
	session, err := s.Session(taskID, "codex", now)
	must(t, err)
	turn, err := s.StartTurn(session.ID, "fix the LOGIN timeout", now)
	must(t, err)
	later := now.Add(time.Hour)
	for _, e := range []struct {
		typ, data string
		at        time.Time
	}{
		{"turn.started", `{"prompt":"fix the LOGIN timeout"}`, now},
		{"command.started", `{"command":"go test ./auth"}`, now},
		{"command", `{"command":"go test ./auth","output":"FAIL login_test.go:12"}`, later},
		{"file_change", `{"status":"completed","changes":[{"path":"login.go","kind":"update"}]}`, later},
		{"message", `{"text":"The login \"timeout\" is now 30s."}`, later},
	} {
		_, err := s.AddEvent(session.ID, turn, e.typ, []byte(e.data), e.at)
		must(t, err)
	}

	hits, err := s.Search(SearchFilter{Text: "login", Limit: 10})
	must(t, err)
	if len(hits) != 3 || hits[0].Type != "message" || hits[1].Type != "command" || hits[2].Type != "turn.started" {
		t.Fatalf("hits, newest first: %+v", hits)
	}
	if h := hits[2]; h.TaskID != taskID || h.TaskTitle != "Fix login" || h.ProjectID != p.ID || h.Provider != "codex" ||
		h.TurnID != turn || h.Snippet != "fix the «LOGIN» timeout" {
		t.Fatalf("hit: %+v", h)
	}
	if hits, _ := s.Search(SearchFilter{Text: `"timeout"`, Limit: 10}); len(hits) != 1 || hits[0].Type != "message" {
		t.Fatalf("quoted text is matched literally: %+v", hits)
	}
	for name, f := range map[string]SearchFilter{
		"limit":    {Text: "login", Limit: 1},
		"since":    {Text: "login", Since: later, Limit: 10},
		"task":     {Text: "login", TaskID: taskID, Limit: 1},
		"project":  {Text: "login", ProjectID: p.ID, Limit: 1},
		"provider": {Text: "login", Provider: "codex", Limit: 1},
	} {
		if hits, err := s.Search(f); err != nil || len(hits) == 0 || hits[0].Type != "message" || (name != "since" && len(hits) != 1) {
			t.Errorf("%s: %+v %v", name, hits, err)
		}
	}
	for name, f := range map[string]SearchFilter{
		"other task":     {Text: "login", TaskID: taskID + 1, Limit: 10},
		"other project":  {Text: "login", ProjectID: p.ID + 1, Limit: 10},
		"other provider": {Text: "login", Provider: "claude", Limit: 10},
		"no match":       {Text: "nothing like it", Limit: 10},
	} {
		if hits, err := s.Search(f); err != nil || len(hits) != 0 {
			t.Errorf("%s: %+v %v", name, hits, err)
		}
	}

	// Removing the repository removes its events from the index too.
	_, _, err = s.RemoveProject(p.ID)
	must(t, err)
	var indexed int
	must(t, s.db.QueryRow(`SELECT count(*) FROM event_text`).Scan(&indexed))
	if indexed != 0 {
		t.Fatalf("%d index rows left after removing the repository", indexed)
	}
}

func TestSearchIndexesEventsStoredBeforeTheMigration(t *testing.T) {
	// Store an event with the migrations an older build had.
	all := migrations
	defer func() { migrations = all }()
	for i, m := range all {
		if strings.Contains(m, "CREATE VIRTUAL TABLE event_text") {
			migrations = all[:i]
		}
	}
	path := filepath.Join(t.TempDir(), "narby.db")
	s := open(t, path)
	_, taskID := newTask(t, s)
	// As the older build wrote it: today's Session reads columns added later.
	result, err := s.db.Exec(`INSERT INTO sessions (task_id, provider, created_at) VALUES (?, 'codex', ?)`, taskID, ms(now))
	must(t, err)
	sessionID, err := result.LastInsertId()
	must(t, err)
	_, err = s.AddEvent(sessionID, 0, "message", []byte(`{"text":"written by an older build"}`), now)
	must(t, err)
	must(t, s.Close())

	migrations = all
	s = open(t, path)
	if hits, err := s.Search(SearchFilter{Text: "older build", Limit: 10}); err != nil || len(hits) != 1 {
		t.Fatalf("hits: %+v %v", hits, err)
	}
}
