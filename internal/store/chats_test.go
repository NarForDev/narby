package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// chatsMigration is the index of the migration that allows several chats
// per task.
func chatsMigration(t *testing.T) int {
	t.Helper()
	for i, m := range migrations {
		if strings.Contains(m, "CREATE TABLE sessions_new") {
			return i
		}
	}
	t.Fatal("no chats migration")
	return 0
}

func TestChatsMigrationKeepsTheSessionAsTheFirstChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "narby.db")
	all := migrations
	defer func() { migrations = all }()
	migrations = all[:chatsMigration(t)]
	s := open(t, path)
	p, taskID := newTask(t, s)
	gone, err := s.CreateTask(p.ID, "Gone", "gone", Goal{}, now)
	must(t, err)
	// The deleted task's session had the highest id: the migration must
	// not hand it out again.
	_, err = s.db.Exec(`INSERT INTO sessions (task_id, provider, thread_id, created_at, model) VALUES (?, 'claude', 'thread-1', ?, 'opus')`, taskID, ms(now))
	must(t, err)
	_, err = s.db.Exec(`INSERT INTO sessions (task_id, provider, created_at) VALUES (?, 'codex', ?)`, gone, ms(now))
	must(t, err)
	_, err = s.db.Exec(`DELETE FROM tasks WHERE id = ?`, gone)
	must(t, err)
	var old Session
	must(t, old.scanLegacy(s, taskID))
	turn, err := s.StartTurn(old.ID, "fix it", now)
	must(t, err)
	seq, err := s.AddEvent(old.ID, turn, "turn.started", []byte(`{"prompt":"fix it"}`), now)
	must(t, err)
	approval, err := s.AddApproval(turn, "command", "go test", "", "", now)
	must(t, err)
	s.Close()

	migrations = all
	s = open(t, path)
	session, err := s.Session(taskID, "codex", now)
	if err != nil || session.ID != old.ID || session.Provider != "claude" || session.ThreadID != "thread-1" || session.Model != "opus" {
		t.Fatalf("migrated session %+v %v, want id %d", session, err, old.ID)
	}
	if events, err := s.Events(session.ID, 0); err != nil || len(events) != 1 || events[0].Seq != seq {
		t.Fatalf("events after migration: %+v %v", events, err)
	}
	if a, err := s.Approval(approval); err != nil || a.TaskID != taskID {
		t.Fatalf("approval after migration: %+v %v", a, err)
	}
	chats, err := s.Chats(taskID)
	if err != nil || len(chats) != 1 || !chats[0].Current || chats[0].Turns != 1 || !chats[0].Running {
		t.Fatalf("chats: %+v %v", chats, err)
	}
	var fk int
	must(t, s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk))
	if fk != 1 {
		t.Fatal("foreign keys are off after migrating")
	}
	next, err := s.AddChat(taskID, "codex", Settings{}, Fork{}, now)
	must(t, err)
	if next.ID <= old.ID+1 {
		t.Fatalf("new chat %d reuses the deleted session's id %d", next.ID, old.ID+1)
	}
}

func TestForeignKeysAreEnforcedAfterMigrating(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	var fk int
	must(t, s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk))
	if fk != 1 {
		t.Fatal("foreign keys are off after migrating")
	}
	if _, err := s.AddEvent(999, 0, "message", []byte(`{}`), now); err == nil {
		t.Fatal("an event for a missing session was stored")
	}
}

// scanLegacy reads a session as the schema before chats stored it.
func (session *Session) scanLegacy(s *Store, taskID int64) error {
	return s.db.QueryRow(`SELECT id, provider FROM sessions WHERE task_id = ?`, taskID).Scan(&session.ID, &session.Provider)
}

func TestChatsAddSelectAndList(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, taskID := newTask(t, s)
	first, err := s.Session(taskID, "codex", now)
	must(t, err)
	turn, err := s.StartTurn(first.ID, "one", now)
	must(t, err)
	must(t, s.EndTurn(turn, "completed", "", now))

	second, err := s.AddChat(taskID, "claude", Settings{Effort: "high"}, Fork{From: first.ID, Seq: 7, Thread: "t-1", Native: true}, now)
	must(t, err)
	if !second.Current || second.Fork.From != first.ID || second.Fork.Seq != 7 || !second.Fork.Native || second.Fork.Thread != "t-1" || second.Effort != "high" {
		t.Fatalf("added chat: %+v", second)
	}
	// Commands that name only the task now address the new chat.
	if cur, err := s.Session(taskID, "codex", now); err != nil || cur.ID != second.ID {
		t.Fatalf("current after add: %+v %v", cur, err)
	}
	if cur, ok, err := s.TaskSession(taskID); err != nil || !ok || cur.ID != second.ID {
		t.Fatalf("task session after add: %+v %v", cur, err)
	}
	must(t, s.SelectChat(taskID, first.ID))
	if cur, _ := s.Session(taskID, "codex", now); cur.ID != first.ID {
		t.Fatalf("current after select: %+v", cur)
	}
	chats, err := s.Chats(taskID)
	if err != nil || len(chats) != 2 || !chats[0].Current || chats[1].Current || chats[0].Turns != 1 || chats[1].Turns != 0 {
		t.Fatalf("chats: %+v %v", chats, err)
	}
	if _, err := s.Chat(taskID, second.ID); err != nil {
		t.Fatal(err)
	}

	other, err := s.CreateTask(p.ID, "Other", "other", Goal{}, now)
	must(t, err)
	if err := s.SelectChat(other, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("selected another task's chat: %v", err)
	}
	if _, err := s.Chat(other, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read another task's chat: %v", err)
	}
	if _, err := s.AddChat(999, "codex", Settings{}, Fork{}, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("chat for a missing task: %v", err)
	}

	// Attention shows the latest turn of any chat.
	later, err := s.StartTurn(second.ID, "two", now)
	must(t, err)
	must(t, s.EndTurn(later, "failed", "boom", now))
	attention, err := s.Attention()
	must(t, err)
	if len(attention) != 1 || attention[0].TurnID != later || attention[0].Provider != "claude" {
		t.Fatalf("attention: %+v", attention)
	}

	// Removing the repository reports every chat, for providers to forget.
	if _, sessions, err := s.RemoveProject(p.ID); err != nil || len(sessions) != 2 {
		t.Fatalf("remove: %+v %v", sessions, err)
	}
}

func TestEventsThroughAndLastEvent(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	session, err := s.Session(taskID, "codex", now)
	must(t, err)
	if last, err := s.LastEvent(session.ID); err != nil || last != 0 {
		t.Fatalf("last of none: %d %v", last, err)
	}
	turn, err := s.StartTurn(session.ID, "x", now)
	must(t, err)
	a, _ := s.AddEvent(session.ID, turn, "turn.started", []byte(`{}`), now)
	b, _ := s.AddEvent(session.ID, turn, "message", []byte(`{}`), now)
	if last, _ := s.LastEvent(session.ID); last != b {
		t.Fatalf("last %d, want %d", last, b)
	}
	if events, err := s.EventsThrough(session.ID, a); err != nil || len(events) != 1 || events[0].Seq != a {
		t.Fatalf("through %d: %+v %v", a, events, err)
	}
}
