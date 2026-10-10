package supervisor

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/NarForDev/suki/internal/store"
)

func TestTaskCreateChoosesItsProvider(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix", Provider: "claude"}, &task))
	var local TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Local", Provider: "ollama"}, &local))
	if err := call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix", Provider: "gpt"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("unknown provider: %v", err)
	}
	db, err := store.Open(filepath.Join(dir, "suki.db"))
	must(t, err)
	defer db.Close()
	if rec, err := db.Session(task.ID, "codex", time.Now()); err != nil || rec.Provider != "claude" {
		t.Fatalf("session %+v %v", rec, err)
	}
	if rec, err := db.Session(local.ID, "codex", time.Now()); err != nil || rec.Provider != "ollama" {
		t.Fatalf("session %+v %v", rec, err)
	}
}
