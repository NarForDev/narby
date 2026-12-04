package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

// chatTurn follows the chat's latest turn until it ends and returns its
// event types, space-separated.
func chatTurn(t *testing.T, dir string, task, chat int64) string {
	t.Helper()
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	var types []string
	must(t, client.Stream(context.Background(), "session.follow", followParams{Task: task, Chat: chat}, func(raw json.RawMessage) error {
		var e store.Event
		must(t, json.Unmarshal(raw, &e))
		types = append(types, e.Type)
		return nil
	}))
	return strings.Join(types, " ")
}

func TestChatsOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	id := task.ID

	var chats []store.ChatInfo
	must(t, call(t, dir, "chat.list", taskParams{Task: id}, &chats))
	if len(chats) != 0 {
		t.Fatalf("chats before the first turn: %+v", chats)
	}
	if err := call(t, dir, "chat.fork", chatForkParams{Task: id}, nil); errCode(err) != "conflict" {
		t.Fatalf("fork with no conversation: %v", err)
	}
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "hello"}, nil))
	chatTurn(t, dir, id, 0)
	must(t, call(t, dir, "chat.list", taskParams{Task: id}, &chats))
	if len(chats) != 1 || !chats[0].Current || chats[0].Turns != 1 {
		t.Fatalf("chats after a turn: %+v", chats)
	}
	first := chats[0].ID

	if err := call(t, dir, "chat.new", chatNewParams{Task: id, Provider: "nope"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("unknown provider: %v", err)
	}
	var second store.Session
	must(t, call(t, dir, "chat.new", chatNewParams{Task: id}, &second))
	if second.Provider != "codex" || !second.Current || second.ID == first {
		t.Fatalf("new chat: %+v", second)
	}
	must(t, call(t, dir, "chat.list", taskParams{Task: id}, &chats))
	if len(chats) != 2 || chats[0].Current || !chats[1].Current {
		t.Fatalf("chats after new: %+v", chats)
	}

	// One chat at a time runs a turn in the task's worktree.
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "wait for me"}, nil))
	err := call(t, dir, "turn.start", turnStartParams{Task: id, Chat: first, Text: "hello again"}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "only one chat at a time") {
		t.Fatalf("second writer: %v", err)
	}
	err = call(t, dir, "turn.start", turnStartParams{Task: id, Chat: first, Text: "later", Queue: true}, nil)
	if errCode(err) != "conflict" || !strings.Contains(err.Error(), "current chat") {
		t.Fatalf("queue for another chat: %v", err)
	}
	must(t, call(t, dir, "turn.stop", taskParams{Task: id}, nil))
	chatTurn(t, dir, id, second.ID)

	if err := call(t, dir, "turn.start", turnStartParams{Task: id, Chat: 99999, Text: "x"}, nil); errCode(err) != "not_found" {
		t.Fatalf("missing chat: %v", err)
	}
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Chat: first, Text: "hello again"}, nil))
	if got := chatTurn(t, dir, id, first); !strings.HasPrefix(got, "turn.started") || !strings.HasSuffix(got, "turn.completed") {
		t.Fatalf("first chat's turn: %s", got)
	}

	var fork store.Session
	must(t, call(t, dir, "chat.fork", chatForkParams{Task: id, Chat: first}, &fork))
	if !fork.Current || fork.Fork.From != first || !fork.Fork.Native || !strings.Contains(fork.Fork.Label(), "native fork") {
		t.Fatalf("fork: %+v", fork)
	}
	if err := call(t, dir, "chat.fork", chatForkParams{Task: id, Chat: 99999}, nil); errCode(err) != "not_found" {
		t.Fatalf("fork of a missing chat: %v", err)
	}
	if err := call(t, dir, "chat.fork", chatForkParams{Task: id, Chat: first, At: 99999}, nil); errCode(err) != "not_found" ||
		!strings.HasSuffix(err.Error(), fmt.Sprintf("event 99999 is not in chat %d", first)) {
		t.Fatalf("fork at a missing event: %v", err)
	}
	if err := call(t, dir, "chat.fork", chatForkParams{Task: id, Chat: first, Provider: "nope"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("fork to an unknown provider: %v", err)
	}

	var selected store.Session
	must(t, call(t, dir, "chat.select", chatParams{Task: id, Chat: first}, &selected))
	if !selected.Current || selected.ID != first {
		t.Fatalf("selected: %+v", selected)
	}
	if err := call(t, dir, "chat.select", chatParams{Task: id, Chat: 99999}, nil); errCode(err) != "not_found" {
		t.Fatalf("select a missing chat: %v", err)
	}
	must(t, call(t, dir, "chat.list", taskParams{Task: id}, &chats))
	if len(chats) != 3 || !chats[0].Current || chats[1].Current || chats[2].Current {
		t.Fatalf("chats: %+v", chats)
	}
}
