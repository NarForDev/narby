package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

// TestDecidingTwiceNamesTheApprovalOnce: the second answer is refused with
// a message that names the approval once, not "approval 1: approval 1 ...".
func TestDecidingTwiceNamesTheApprovalOnce(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	var started agent.Started
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "run the tests"}, &started))
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	var approvalID int64
	must(t, client.Stream(context.Background(), "session.follow", followParams{Task: task.ID, After: started.After}, func(raw json.RawMessage) error {
		var e store.Event
		must(t, json.Unmarshal(raw, &e))
		if e.Type == "approval" {
			var pending []store.Approval
			must(t, call(t, dir, "approval.list", nil, &pending))
			approvalID = pending[0].ID
			must(t, call(t, dir, "approval.decide", decideParams{ID: approvalID, Decision: "accept"}, nil))
		}
		return nil
	}))

	err = call(t, dir, "approval.decide", decideParams{ID: approvalID, Decision: "accept"}, nil)
	name := fmt.Sprintf("approval %d", approvalID)
	if errCode(err) != "conflict" || strings.Count(err.Error(), name) != 1 {
		t.Fatalf("decided twice: %v", err)
	}
	if err := call(t, dir, "approval.decide", decideParams{ID: 999, Decision: "accept"}, nil); errCode(err) != "not_found" ||
		!strings.Contains(err.Error(), "approval 999") {
		t.Fatalf("unknown approval: %v", err)
	}
}

// TestClearingTheQueueIsNotedInTheTurn: the running turn shows that the
// messages it showed as queued were dropped.
func TestClearingTheQueueIsNotedInTheTurn(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "wait for me"}, nil))
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "later", Queue: true}, nil))
	must(t, call(t, dir, "queue.clear", taskParams{Task: task.ID}, nil))
	must(t, call(t, dir, "queue.clear", taskParams{Task: task.ID}, nil)) // nothing left: not noted again
	must(t, call(t, dir, "turn.stop", taskParams{Task: task.ID}, nil))
	if got := latestTurn(t, dir, task.ID); !strings.Contains(got, "queued later\nqueue.cleared\n") || strings.Count(got, "queue.cleared") != 1 {
		t.Fatalf("turn:\n%s", got)
	}
}
