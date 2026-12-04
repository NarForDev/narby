package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/claude/claudetest"
	"github.com/NarForDev/narby/internal/codex/codextest"
)

func TestCodexListsModelsAcrossPages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	models, err := Codex(codextest.Command(t, codextest.Options{}), "test").Models(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []Model{
		{ID: "gpt-fake", Name: "GPT Fake", Default: true, Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
		{ID: "gpt-fake-mini", Name: "GPT Fake Mini", Efforts: []string{"low", "medium"}, DefaultEffort: "low"},
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models %+v", models)
	}
	// Codex failing to list them is the provider being unavailable.
	_, err = Codex(codextest.Command(t, codextest.Options{ModelCursor: "again"}), "test").Models(ctx)
	if !errors.Is(err, ErrUnavailable) || err.Error() != `list codex models: model/list repeated the page cursor "again"` {
		t.Fatalf("listing fails: %v", err)
	}
}

// turnStarts returns the turn/start requests the fake Codex received.
func turnStarts(t *testing.T, log string) []map[string]any {
	var out []map[string]any
	for _, l := range codextest.ReadLog(t, log) {
		if l.Method == "turn/start" {
			var p map[string]any
			must(t, json.Unmarshal(l.Params, &p))
			out = append(out, p)
		}
	}
	return out
}

// TestCodexAppliesSettings: the model and effort go in the turn request.
// Codex keeps a thread's model and effort for later turns, so unset ones
// are sent as Codex's listed defaults: resetting a setting takes effect.
func TestCodexAppliesSettings(t *testing.T) {
	e := setup(t, codextest.Options{})
	steps := []struct {
		set                   Settings
		wantModel, wantEffort string
	}{
		{Settings{}, "gpt-fake", "medium"},
		{Settings{Model: "gpt-fake-mini", Effort: "medium"}, "gpt-fake-mini", "medium"},
		{Settings{Model: "gpt-fake-mini"}, "gpt-fake-mini", "low"}, // that model's default effort
		{Settings{}, "gpt-fake", "medium"},                         // reset to the defaults
	}
	for i, s := range steps {
		must(t, e.m.SetSettings(e.task, s.set))
		if outcome(t, e.turn(t, "hello", nil)) != "completed" {
			t.Fatalf("turn %d", i)
		}
	}
	starts := turnStarts(t, e.log)
	if len(starts) != len(steps) {
		t.Fatalf("turn/start requests: %v", starts)
	}
	for i, s := range steps {
		if starts[i]["model"] != s.wantModel || starts[i]["effort"] != s.wantEffort {
			t.Errorf("turn %d with %+v: %v", i, s.set, starts[i])
		}
	}
}

func TestCodexRefusesPersonality(t *testing.T) {
	e := setup(t, codextest.Options{})
	must(t, e.m.SetSettings(e.task, Settings{Personality: "friendly"}))
	if outcome(t, e.turn(t, "hi", nil)) != "failed" {
		t.Fatal("a turn with a personality did not fail")
	}
	if len(turnStarts(t, e.log)) != 0 {
		t.Fatal("codex was asked to start the turn")
	}
}

func TestClaudeSettings(t *testing.T) {
	if _, err := Claude(nil).Models(context.Background()); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("models: %v", err)
	}
	e := setupClaude(t, claudetest.Options{})
	must(t, e.m.SetSettings(e.task, Settings{Model: "sonnet", Effort: "high"}))
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("turn")
	}
	runs := claudetest.ReadLog(t, e.log)
	if len(runs) != 1 {
		t.Fatalf("runs %q", runs)
	}
	args := runs[0]
	if i := slices.Index(args, "--model"); i < 0 || args[i+1] != "sonnet" {
		t.Errorf("model not passed: %q", args)
	}
	if i := slices.Index(args, "--effort"); i < 0 || args[i+1] != "high" {
		t.Errorf("effort not passed: %q", args)
	}
	for _, bad := range []Settings{{Personality: "terse"}, {Effort: "extreme"}, {Model: "--dangerously-skip-permissions"}, {Model: "a b"}} {
		must(t, e.m.SetSettings(e.task, bad))
		if outcome(t, e.turn(t, "hello", nil)) != "failed" {
			t.Errorf("%+v was not refused", bad)
		}
	}
	if len(claudetest.ReadLog(t, e.log)) != 1 {
		t.Fatal("claude was started with refused settings")
	}
}
