package tui

import "testing"

func TestChatShowsAndChoosesTheModel(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	for _, call := range [][2]any{
		{"project.add", map[string]string{"path": repo}},
		{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		{"task.start", map[string]int64{"id": 1}},
	} {
		if err := c.call(call[0].(string), call[1], nil); err != nil {
			t.Fatal(err)
		}
	}
	h := start(t, dir, repo)
	h.until("Fix · idle")
	h.key("ctrl+t")
	h.typeLine("/model gpt-fake")
	h.until("✗ open a task's tab to choose its model")
	h.typeLine("/chat 1")
	h.until("codex, its defaults · narby/1-fix")
	h.typeLine("/model")
	h.until("│ ran: models --provider codex")
	h.typeLine("/model gpt-fake-mini low")
	h.until("│ ran: task set 1 --model gpt-fake-mini --effort low")
	h.typeLine("/effort medium")
	h.until("│ ran: task set 1 --effort medium")
	h.typeLine("/effort")
	h.until("✗ usage: /model")

	// The header follows settings changed elsewhere once a command has run.
	if err := c.call("task.settings.set", map[string]any{"task": 1, "model": "gpt-fake-mini"}, nil); err != nil {
		t.Fatal(err)
	}
	h.typeLine("/task show")
	h.until("codex, model gpt-fake-mini")
}
