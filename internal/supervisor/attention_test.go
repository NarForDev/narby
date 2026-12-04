package supervisor

import (
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

func TestAttentionOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if err := call(t, dir, "attention.seen", taskParams{Task: 99}, nil); errCode(err) != "not_found" {
		t.Fatalf("seen for a missing task: %v", err)
	}

	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "please fail"}, nil))
	latestTurn(t, dir, task.ID)
	var list []store.Attention
	must(t, call(t, dir, "attention.list", nil, &list))
	if len(list) != 1 || list[0].TaskID != task.ID || list[0].TurnState != "failed" || list[0].SeenTurn != 0 {
		t.Fatalf("after a failed turn: %+v", list)
	}
	must(t, call(t, dir, "attention.seen", taskParams{Task: task.ID}, nil))
	must(t, call(t, dir, "attention.list", nil, &list))
	if list[0].SeenTurn != list[0].TurnID {
		t.Fatalf("after seen: %+v", list)
	}
}
