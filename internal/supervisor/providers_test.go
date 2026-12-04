package supervisor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

// TestRemovingARepoForgetsOllamaHistory: an Ollama conversation's history,
// which holds file contents the model read, is kept while its task is
// archived and deleted with the task.
func TestRemovingARepoForgetsOllamaHistory(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	db, err := store.Open(filepath.Join(dir, "narby.db"))
	must(t, err)
	defer db.Close()
	var paths []string
	for _, title := range []string{"Kept", "Archived"} {
		var task TaskView
		must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: title, Provider: "ollama"}, &task))
		rec, err := db.Session(task.ID, "ollama", time.Now())
		must(t, err)
		thread := fmt.Sprintf("ollama-%016x", task.ID)
		must(t, db.SetThread(rec.ID, thread))
		path := filepath.Join(dir, "ollama", thread+".json")
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, []byte("[]"), 0o600))
		paths = append(paths, path)
		if title == "Archived" {
			must(t, call(t, dir, "task.archive", idParams{ID: task.ID}, nil))
		}
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("history deleted before its task: %v", err)
		}
	}
	must(t, call(t, dir, "project.remove", idParams{ID: project.ID}, nil))
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("history outlived its task: %s: %v", path, err)
		}
	}
}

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
	db, err := store.Open(filepath.Join(dir, "narby.db"))
	must(t, err)
	defer db.Close()
	if rec, err := db.Session(task.ID, "codex", time.Now()); err != nil || rec.Provider != "claude" {
		t.Fatalf("session %+v %v", rec, err)
	}
	if rec, err := db.Session(local.ID, "codex", time.Now()); err != nil || rec.Provider != "ollama" {
		t.Fatalf("session %+v %v", rec, err)
	}
}
