package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

type fakeMemory struct{ kept []string }

func (m *fakeMemory) Remember(text string) (string, error) {
	m.kept = append(m.kept, text)
	return "Kept as note #1.", nil
}
func (m *fakeMemory) Recall(query string) (string, error) { return "- #1 (user): " + query, nil }

func TestOllamaGetsBriefAndMemoryTools(t *testing.T) {
	f := newFakeOllama(t, toolsThen("done", callTool("remember", map[string]string{"text": "use decimal"})))
	e := setupOllama(t, f, llama)
	mem := &fakeMemory{}
	started, err := e.m.StartWith(e.task, e.cwd, "hello", TurnOptions{Brief: "Objective: export CSV", Memory: mem})
	must(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var events []store.Event
	must(t, e.m.Follow(ctx, e.task, started.After, func(ev store.Event) error { events = append(events, ev); return nil }))
	e.m.Wait()

	if outcome(t, events) != "completed" || strings.Join(mem.kept, "|") != "use decimal" {
		t.Fatalf("outcome %s, kept %q", outcome(t, events), mem.kept)
	}
	req := f.request(t, 0)
	if len(req.Tools) != len(ollamaTools)+len(memoryTools) {
		t.Fatalf("tools: %d", len(req.Tools))
	}
	system := req.Messages[0].Content
	if !strings.Contains(system, "Objective: export CSV") || !strings.Contains(system, "remember keeps one short note") {
		t.Fatalf("system prompt: %s", system)
	}
	if got := f.toolResults(t, 1); len(got) != 1 || got[0] != "Kept as note #1." {
		t.Fatalf("tool result: %q", got)
	}
	if !strings.Contains(types(events), "notice") {
		t.Fatalf("no brief notice: %s", types(events))
	}
}

func TestMemoryToolsNeedMemory(t *testing.T) {
	r := openRun(t, t.TempDir())
	if got := call(t, r, "remember", map[string]string{"text": "x"}); !strings.Contains(got, "not available") {
		t.Fatalf("without memory: %s", got)
	}
	r.opts.Memory = &fakeMemory{}
	if got := call(t, r, "recall", map[string]string{"query": "csv"}); got != "- #1 (user): csv" {
		t.Fatalf("recall: %s", got)
	}
}
