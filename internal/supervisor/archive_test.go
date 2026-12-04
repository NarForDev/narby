package supervisor

import (
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
)

func TestArchiveAndRestoreOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task, other TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Other"}, &other))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))

	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "wait for me"}, nil))
	if err := call(t, dir, "task.archive", idParams{ID: task.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("archived during a turn: %v", err)
	}
	must(t, call(t, dir, "turn.stop", taskParams{Task: task.ID}, nil))

	var archived TaskView
	must(t, call(t, dir, "task.archive", idParams{ID: task.ID}, &archived))
	if archived.ArchivedAt == nil || archived.Workspace == nil || archived.Workspace.State != "ready" {
		t.Fatalf("archived: %+v", archived)
	}
	if err := call(t, dir, "task.archive", idParams{ID: task.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("archived twice: %v", err)
	}
	var list []TaskView
	must(t, call(t, dir, "task.list", nil, &list))
	if len(list) != 1 || list[0].ID != other.ID {
		t.Fatalf("list: %+v", list)
	}
	must(t, call(t, dir, "task.list", taskListParams{Archived: true}, &list))
	if len(list) != 1 || list[0].ID != task.ID {
		t.Fatalf("archived list: %+v", list)
	}
	if err := call(t, dir, "task.list", "x", nil); errCode(err) != "bad_request" {
		t.Fatalf("bad params: %v", err)
	}

	var restored TaskView
	must(t, call(t, dir, "task.restore", idParams{ID: task.ID}, &restored))
	if restored.ArchivedAt != nil {
		t.Fatalf("restored: %+v", restored)
	}
	if err := call(t, dir, "task.restore", idParams{ID: task.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("restored twice: %v", err)
	}
	for _, method := range []string{"task.archive", "task.restore"} {
		if err := call(t, dir, method, idParams{ID: 999}, nil); errCode(err) != "not_found" {
			t.Errorf("%s unknown task: %v", method, err)
		}
	}
}
