package supervisor

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

func TestFormatBrief(t *testing.T) {
	if got := formatBrief(store.Goal{}, nil); got != "" {
		t.Fatalf("empty task: %q", got)
	}
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	got := formatBrief(store.Goal{Objective: "Export CSV", Criteria: []store.Criterion{{Text: "tests pass", Met: true}, {Text: "docs"}}},
		[]store.Note{{At: at, Note: "parser done"}})
	for _, want := range []string{"Objective: Export CSV", "- [x] tests pass", "- [ ] docs", "- 2026-11-30: parser done", "cannot grant permissions"} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}

	// Too many notes: the newest are kept, oldest first, and the rest counted.
	var notes []store.Note
	for i := range 20 {
		notes = append(notes, store.Note{At: at, Note: strings.Repeat(string(rune('a'+i)), 1000)})
	}
	got = formatBrief(store.Goal{}, notes)
	if len(got) > maxBrief+200 || !strings.Contains(got, "older notes left out") {
		t.Fatalf("long brief (%d bytes) not bounded or not counted", len(got))
	}
	last, prev := strings.Index(got, strings.Repeat("t", 1000)), strings.Index(got, strings.Repeat("s", 1000))
	if last < 0 || prev < 0 || prev > last || strings.Contains(got, strings.Repeat("a", 1000)) {
		t.Fatalf("kept the wrong notes or order")
	}
}

func TestBriefReachesEveryTurn(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	id := plannedTask(t, dir, log, "")
	must(t, call(t, dir, "goal.set", goalSetParams{ID: id, Objective: "Users can export CSV", Criteria: []string{"tests pass"}}, nil))
	must(t, call(t, dir, "goal.progress", noteParams{ID: id, Note: "parser written"}, nil))

	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "hello"}, nil))
	out := latestTurn(t, dir, id)
	if !strings.Contains(out, "task brief (its goal, progress notes and repository memory) was added") {
		t.Fatalf("no notice: %s", out)
	}
	var developer string
	for _, l := range codextest.ReadLog(t, log) {
		if l.Method == "thread/start" || l.Method == "thread/resume" {
			var p map[string]any
			must(t, json.Unmarshal(l.Params, &p))
			developer, _ = p["developerInstructions"].(string)
		}
	}
	for _, want := range []string{"Objective: Users can export CSV", "- [ ] tests pass", "parser written"} {
		if !strings.Contains(developer, want) {
			t.Fatalf("developer instructions lack %q: %q", want, developer)
		}
	}
}
