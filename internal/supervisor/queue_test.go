package supervisor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

// latestTurn follows the task's latest turn until it ends and returns its
// event types and texts, one per line.
func latestTurn(t *testing.T, dir string, task int64) string {
	t.Helper()
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	var b strings.Builder
	must(t, client.Stream(context.Background(), "session.follow", followParams{Task: task}, func(raw json.RawMessage) error {
		var e store.Event
		must(t, json.Unmarshal(raw, &e))
		var d map[string]any
		_ = json.Unmarshal(e.Data, &d)
		b.WriteString(e.Type)
		for _, k := range []string{"prompt", "text"} {
			if v, ok := d[k].(string); ok {
				b.WriteString(" " + v)
			}
		}
		b.WriteString("\n")
		return nil
	}))
	return b.String()
}

func TestQueueAndSteerOverIPC(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{LogFile: log}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	id := task.ID
	if err := call(t, dir, "turn.steer", steerParams{Task: id, Text: "faster"}, nil); errCode(err) != "conflict" {
		t.Fatalf("steer with no turn: %v", err)
	}

	// While a turn runs: steer it, and queue a message.
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "wait for me"}, nil))
	must(t, call(t, dir, "turn.steer", steerParams{Task: id, Text: "focus on tests"}, nil))
	var queued TurnStart
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "then say hello", Queue: true}, &queued))
	if queued.Queued == nil || queued.Queued.Text != "then say hello" || queued.TurnID != 0 {
		t.Fatalf("queued: %+v", queued)
	}
	var tasks []TaskView
	must(t, call(t, dir, "task.list", nil, &tasks))
	if !tasks[0].Running || tasks[0].Queued != 1 {
		t.Fatalf("task while running with one queued: %+v", tasks[0])
	}
	var steered bool
	for _, l := range codextest.ReadLog(t, log) {
		steered = steered || l.Method == "turn/steer" && strings.Contains(string(l.Params), `"expectedTurnId":"turn-`)
	}
	if !steered {
		t.Fatal("turn/steer was not sent with the running turn's id")
	}

	// A stopped turn leaves the queue paused.
	must(t, call(t, dir, "turn.stop", taskParams{Task: id}, nil))
	got := latestTurn(t, dir, id)
	for _, want := range []string{"steer focus on tests\n", "message Noted: focus on tests\n", "queued then say hello\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("stopped turn lacks %q:\n%s", want, got)
		}
	}
	var queue []store.Queued
	must(t, call(t, dir, "queue.list", taskParams{Task: id}, &queue))
	if len(queue) != 1 {
		t.Fatalf("queue after stop: %+v", queue)
	}

	// queue.send resumes it.
	must(t, call(t, dir, "queue.send", taskParams{Task: id}, nil))
	if got := latestTurn(t, dir, id); !strings.HasPrefix(got, "turn.started then say hello\n") {
		t.Fatalf("sent turn:\n%s", got)
	}
	if err := call(t, dir, "queue.send", taskParams{Task: id}, nil); errCode(err) != "conflict" {
		t.Fatalf("send with an empty queue: %v", err)
	}

	// After a completed turn the next queued message starts by itself.
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "run the tests"}, nil))
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "hello again", Queue: true}, nil))
	var pending []store.Approval
	for len(pending) == 0 {
		must(t, call(t, dir, "approval.list", nil, &pending))
	}
	must(t, call(t, dir, "approval.decide", decideParams{ID: pending[0].ID, Decision: "accept"}, nil))
	for {
		got := latestTurn(t, dir, id)
		if strings.HasPrefix(got, "turn.started hello again\n") {
			break
		}
		if !strings.HasPrefix(got, "turn.started run the tests\n") {
			t.Fatalf("unexpected turn:\n%s", got)
		}
	}
	must(t, call(t, dir, "queue.list", taskParams{Task: id}, &queue))
	if len(queue) != 0 {
		t.Fatalf("queue after draining: %+v", queue)
	}

	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "wait", Queue: true}, nil)) // idle: starts
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "x", Queue: true}, nil))
	var cleared map[string]int64
	must(t, call(t, dir, "queue.clear", taskParams{Task: id}, &cleared))
	if cleared["cleared"] != 1 {
		t.Fatalf("cleared: %v", cleared)
	}
	must(t, call(t, dir, "turn.stop", taskParams{Task: id}, nil))
}
