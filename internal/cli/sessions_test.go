package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

func TestSearchFindsChatText(t *testing.T) {
	activeTask(t)
	if _, _, err := execute("chat", "1", "hello"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute("search", "fake CODEX", "--task", "1", "--since", "1d")
	if err != nil || !strings.Contains(out, "task 1 · Fix login · ") || !strings.Contains(out, " · message\n  Hello from «fake codex».\n") {
		t.Fatalf("search: %v\n%s", err, out)
	}
	out, _, err = execute("search", "hello", "--limit", "1")
	if err != nil || !strings.Contains(out, "Showing the newest 1 matches") {
		t.Fatalf("limited search: %v\n%s", err, out)
	}
	out, _, err = execute("search", "hello", "--json", "--provider", "codex", "--repo", "1")
	var hits []store.SearchHit
	if err != nil || json.Unmarshal([]byte(out), &hits) != nil || len(hits) != 2 || hits[1].Type != "turn.started" {
		t.Fatalf("search --json: %v %q", err, out)
	}
	if out, _, err := execute("search", "nothing like it"); err != nil || out != "No matches.\n" {
		t.Fatalf("no matches: %v %q", err, out)
	}
	if _, _, err := execute("search", "hi"); err == nil || !strings.Contains(err.Error(), "3 to") {
		t.Fatalf("short text: %v", err)
	}
	if _, _, err := execute("search", "hello", "--since", "last week"); err == nil || !strings.Contains(err.Error(), "invalid --since") {
		t.Fatalf("bad --since: %v", err)
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.Local)
	for in, want := range map[string]time.Time{
		"":           {},
		"7d":         now.AddDate(0, 0, -7),
		"36h":        now.Add(-36 * time.Hour),
		"2026-10-01": time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local),
	} {
		if got, err := parseSince(in, now); err != nil || !got.Equal(want) {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"-1d", "-2h", "yesterday", "d"} {
		if _, err := parseSince(in, now); err == nil {
			t.Errorf("%q parsed", in)
		}
	}
}

func TestExportWritesARedactedTranscript(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("export", "1"); err != nil || !strings.Contains(out, "Provider: none yet") || !strings.Contains(out, "No conversation yet.") {
		t.Fatalf("export before a chat: %v\n%s", err, out)
	}
	const token = "sk-proj-FAKEabcdefghijklmnop0123456789"
	if _, _, err := execute("chat", "1", "hello, use OPENAI_API_KEY="+token); err != nil {
		t.Fatal(err)
	}

	out, _, err := execute("export", "1")
	if err != nil || strings.Contains(out, token) {
		t.Fatalf("md: %v\n%s", err, out)
	}
	for _, want := range []string{"# Task 1: Fix login\n", "Provider: codex", "hello, use OPENAI_API_KEY=[redacted]\n", "\nHello from fake codex.\n", "*Turn completed*"} {
		if !strings.Contains(out, want) {
			t.Fatalf("md lacks %q:\n%s", want, out)
		}
	}

	out, _, err = execute("export", "1", "--format", "json")
	var doc struct {
		Task   map[string]any `json:"task"`
		Events []store.Event  `json:"events"`
	}
	if err != nil || strings.Contains(out, token) || json.Unmarshal([]byte(out), &doc) != nil || doc.Task["provider"] != "codex" ||
		len(doc.Events) < 3 || doc.Events[0].Type != "turn.started" {
		t.Fatalf("json: %v\n%s", err, out)
	}

	file := filepath.Join(t.TempDir(), "t.ndjson")
	out, _, err = execute("export", "1", "--format", "ndjson", "--no-tool-output", "-o", file)
	if err != nil || !strings.HasPrefix(out, "Exported ") || !strings.HasSuffix(out, " to "+file+"\n") {
		t.Fatalf("ndjson to file: %v %q", err, out)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var last store.Event
	if strings.Contains(string(data), token) || json.Unmarshal([]byte(lines[len(lines)-1]), &last) != nil || last.Type != "turn.completed" {
		t.Fatalf("ndjson:\n%s", data)
	}

	if _, _, err := execute("export", "1", "--format", "html"); err == nil || !strings.Contains(err.Error(), "invalid --format") {
		t.Fatalf("bad format: %v", err)
	}
	if _, _, err := execute("export", "9"); err == nil {
		t.Fatal("exported an unknown task")
	}
}
