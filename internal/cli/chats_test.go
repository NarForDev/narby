package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/store"
)

func TestChatNewListSelectAndFork(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("chat", "list", "1"); err != nil || !strings.Contains(out, "No chats yet") {
		t.Fatalf("list before a turn: %v\n%s", err, out)
	}
	if _, _, err := execute("chat", "1", "hello"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute("chat", "new", "1")
	if err != nil || out != "Started chat 2 (codex) on task 1; it is now current.\n" {
		t.Fatalf("new: %v\n%s", err, out)
	}
	if _, _, err := execute("chat", "new", "1", "--provider", "nope"); err == nil {
		t.Fatal("new chat with an unknown provider")
	}
	// The task's next message goes to the current chat; --chat sends to another.
	if out, _, err := execute("chat", "1", "hello", "--detach"); err != nil || !strings.Contains(out, "Follow it with `narby chat 1`") {
		t.Fatalf("send to current: %v\n%s", err, out)
	}
	if _, _, err := execute("chat", "1"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute("chat", "1", "again", "--chat", "1"); err != nil || !strings.Contains(out, "Hello from fake codex.") {
		t.Fatalf("send to chat 1: %v\n%s", err, out)
	}
	out, _, err = execute("chat", "fork", "1", "--chat", "1")
	if err != nil || !strings.Contains(out, "Created chat 3 (codex) on task 1, forked from chat 1 at event ") || !strings.Contains(out, "(native fork)") {
		t.Fatalf("fork: %v\n%s", err, out)
	}
	if out, _, err := execute("chat", "select", "1", "2"); err != nil || out != "Selected chat 2 (codex) on task 1; it is now current.\n" {
		t.Fatalf("select: %v\n%s", err, out)
	}
	if _, _, err := execute("chat", "select", "1", "99"); err == nil {
		t.Fatal("selected a missing chat")
	}
	out, _, err = execute("chat", "list", "1")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[1], " 1 ") || !strings.HasPrefix(lines[2], "*2 ") ||
		!strings.Contains(lines[3], "forked from chat 1") || !strings.Contains(lines[1], "2  ") {
		t.Fatalf("list:\n%s", out)
	}
	out, _, err = execute("chat", "list", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var chats []store.ChatInfo
	if err := json.Unmarshal([]byte(out), &chats); err != nil || len(chats) != 3 || !chats[2].Fork.Native || chats[2].Fork.From != 1 {
		t.Fatalf("json: %v %+v", err, chats)
	}
	if strings.Contains(out, `"replay"`) || strings.Contains(out, "fork_thread") {
		t.Fatalf("json shows fork internals:\n%s", out)
	}
}
