package transcript

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/store"
)

func TestCleanRemovesTerminalControl(t *testing.T) {
	in := "\x1b[31mred\x1b[0m \x1b]0;evil title\x07ok\r\n\ttab\x07\u009b"
	if got := Clean(in); got != "red ok\n\ttab" {
		t.Fatalf("Clean = %q", got)
	}
	// A raw 8-bit CSI byte is invalid UTF-8: it is written as U+FFFD, never as itself.
	if got := Clean("a\x9b[2Jb"); strings.Contains(got, "\x9b") {
		t.Fatalf("clean kept a raw CSI byte: %q", got)
	}
	// Trojan Source: an override that would display "admin" text reversed.
	if got := Clean("if user != ‮admin⁦ {"); got != "if user != <U+202E>admin<U+2066> {" {
		t.Fatalf("clean kept bidi controls: %q", got)
	}
}

func TestFormatKindsAndCleaning(t *testing.T) {
	event := func(typ string, data map[string]any) store.Event {
		raw, _ := json.Marshal(data)
		return store.Event{Type: typ, Data: raw}
	}
	for _, c := range []struct {
		event store.Event
		want  []Line
	}{
		{event("turn.started", map[string]any{"prompt": "fix it\x1b[2J"}), []Line{{Prompt, "› fix it", ""}}},
		{event("delta", map[string]any{"text": "partial"}), nil},
		{event("queue.cleared", map[string]any{"cleared": 2}), []Line{{Plain, "⧗ queue cleared: 2 queued message(s) dropped", ""}}},
		{event("message", map[string]any{"text": "one\ntwo\n"}), []Line{{Reply, "one", ""}, {Reply, "two", ""}}},
		{event("command", map[string]any{"exit_code": 2, "duration_ms": 5, "output": "boom\n"}), []Line{{Bad, "  exit 2 in 5ms", ""}, {Plain, "  │ boom", ""}}},
		{event("approval", map[string]any{"kind": "command", "detail": "curl x", "cwd": "/wt"}), []Line{{Warn, "? The agent asks to run: curl x", ""}, {Plain, "  in /wt", ""}}},
		{event("usage", map[string]any{"input_tokens": 150, "cached_input_tokens": 30, "output_tokens": 15}), []Line{{Plain, "  150 tokens in (30 cached), 15 out", ""}}},
		{event("usage", map[string]any{"input_tokens": 9, "output_tokens": 2, "session_cost_usd": 0.5}), []Line{{Plain, "  9 tokens in, 2 out · conversation ≈ $0.5000 (Claude Code's estimate)", ""}}},
		{event("turn.completed", map[string]any{"state": "completed"}), []Line{{Good, "✓ turn completed", ""}}},
		{event("turn.completed", map[string]any{"state": "failed", "error": "model down"}), []Line{{Bad, "✗ turn failed: model down", ""}}},
	} {
		got, err := Format(c.event)
		if err != nil || len(got) != len(c.want) {
			t.Fatalf("%s: %+v %v", c.event.Type, got, err)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s line %d: %+v, want %+v", c.event.Type, i, got[i], c.want[i])
			}
		}
	}
}
