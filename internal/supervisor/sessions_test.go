package supervisor

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

// chatTask creates and starts a task and runs one turn with text to the end.
func chatTask(t *testing.T, dir, text string) TaskView {
	t.Helper()
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix login"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	var started agent.Started
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: text}, &started))
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	errDone := context.Canceled
	err = client.Stream(context.Background(), "session.follow", followParams{Task: task.ID, After: started.After}, func(raw json.RawMessage) error {
		var e store.Event
		must(t, json.Unmarshal(raw, &e))
		if e.Type == "turn.completed" {
			return errDone
		}
		return nil
	})
	if err != errDone && err != nil {
		t.Fatal(err)
	}
	return task
}

func TestSearchOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	task := chatTask(t, dir, "say hello")

	var hits []store.SearchHit
	must(t, call(t, dir, "search", searchParams{Text: "  FAKE codex "}, &hits))
	if len(hits) != 1 || hits[0].Type != "message" || hits[0].TaskID != task.ID || hits[0].Snippet != "Hello from «fake codex»." {
		t.Fatalf("hits: %+v", hits)
	}
	must(t, call(t, dir, "search", searchParams{Text: "hello", Task: task.ID, Project: task.ProjectID, Provider: "codex", Limit: 1}, &hits))
	if len(hits) != 1 || hits[0].Type != "message" {
		t.Fatalf("newest hit: %+v", hits)
	}
	must(t, call(t, dir, "search", searchParams{Text: "hello", Since: time.Now().Add(time.Hour)}, &hits))
	if len(hits) != 0 {
		t.Fatalf("hits from the future: %+v", hits)
	}
	for name, p := range map[string]searchParams{
		"short text":   {Text: " ab "},
		"limit":        {Text: "hello", Limit: maxSearchLimit + 1},
		"unknown task": {Text: "hello", Task: 999},
		"unknown repo": {Text: "hello", Project: 999},
	} {
		want := "bad_request"
		if name == "unknown task" || name == "unknown repo" {
			want = "not_found"
		}
		if err := call(t, dir, "search", p, nil); errCode(err) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func exportParts(t *testing.T, dir string, task int64) ([]ExportPart, error) {
	t.Helper()
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	var parts []ExportPart
	err = client.Stream(context.Background(), "session.export", taskParams{Task: task}, func(raw json.RawMessage) error {
		var p ExportPart
		must(t, json.Unmarshal(raw, &p))
		parts = append(parts, p)
		return nil
	})
	return parts, err
}

func TestExportOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	task := chatTask(t, dir, "say hello")
	parts, err := exportParts(t, dir, task.ID)
	must(t, err)
	if len(parts) < 4 || parts[0].Task == nil || parts[0].Task.Title != "Fix login" || parts[0].Task.Provider != "codex" ||
		parts[1].Event == nil || parts[1].Event.Type != "turn.started" || parts[len(parts)-1].Event.Type != "turn.completed" {
		t.Fatalf("parts: %+v", parts)
	}
	var other TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: task.ProjectID, Title: "Later"}, &other))
	if parts, err := exportParts(t, dir, other.ID); err != nil || len(parts) != 1 || parts[0].Task.Provider != "" {
		t.Fatalf("no conversation: %+v %v", parts, err)
	}
	if _, err := exportParts(t, dir, 999); errCode(err) != "not_found" {
		t.Fatalf("unknown task: %v", err)
	}
}
