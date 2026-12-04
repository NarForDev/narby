package supervisor

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

func TestMemoryReachesTurnsOfEveryTask(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	id := plannedTask(t, dir, log, "")
	var task TaskView
	must(t, call(t, dir, "task.show", idParams{ID: id}, &task))
	project := task.ProjectID

	for _, bad := range []memoryParams{{Project: project, Text: "  "}, {Project: project, Text: strings.Repeat("x", maxText+1)}} {
		if err := call(t, dir, "memory.add", bad, nil); errCode(err) != "bad_request" {
			t.Fatalf("add %d bytes: %v", len(bad.Text), err)
		}
	}
	if err := call(t, dir, "memory.add", memoryParams{Project: 999, Text: "x"}, nil); errCode(err) != "not_found" {
		t.Fatalf("unknown repository: %v", err)
	}
	var note store.Memory
	must(t, call(t, dir, "memory.add", memoryParams{Project: project, Text: "Reports use decimal, never float"}, &note))
	must(t, call(t, dir, "memory.add", memoryParams{Project: project, Text: "API errors go through apierr.Write"}, nil))
	var list []store.Memory
	must(t, call(t, dir, "memory.list", memoryParams{Project: project, Query: "DECIMAL"}, &list))
	if len(list) != 1 || list[0].ID != note.ID || list[0].Source != "user" {
		t.Fatalf("search: %+v", list)
	}

	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "hello"}, nil))
	latestTurn(t, dir, id)
	var developer string
	for _, l := range codextest.ReadLog(t, log) {
		if l.Method == "thread/start" || l.Method == "thread/resume" {
			var p map[string]any
			must(t, json.Unmarshal(l.Params, &p))
			developer, _ = p["developerInstructions"].(string)
		}
	}
	if !strings.Contains(developer, "Repository memory") || !strings.Contains(developer, "(user): Reports use decimal") {
		t.Fatalf("developer instructions: %q", developer)
	}

	if err := call(t, dir, "memory.remove", memoryParams{Project: project, ID: 12345}, nil); errCode(err) != "not_found" {
		t.Fatalf("remove unknown: %v", err)
	}
	must(t, call(t, dir, "memory.remove", memoryParams{Project: project, ID: note.ID}, nil))
	must(t, call(t, dir, "memory.list", memoryParams{Project: project}, &list))
	if len(list) != 1 {
		t.Fatalf("after remove: %+v", list)
	}
}

func TestTaskMemoryRecordsTheAgent(t *testing.T) {
	m := taskMemory{}
	if _, err := m.Remember(" "); err == nil {
		t.Fatal("empty note kept")
	}
	if got := memoryLine(store.Memory{ID: 3, TaskID: 8, Source: "codex", Text: "streams rows"}); got != "- #3 (codex agent, task 8): streams rows\n" {
		t.Fatalf("line: %q", got)
	}
}
