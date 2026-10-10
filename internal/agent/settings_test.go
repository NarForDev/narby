package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/NarForDev/suki/internal/claude/claudetest"
	"github.com/NarForDev/suki/internal/codex/codextest"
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

// TestCodexAppliesSettings: the model and effort go in the turn request;
// unset ones are left out so Codex keeps its own choice.
func TestCodexAppliesSettings(t *testing.T) {
	e := setup(t, codextest.Options{})
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("first turn")
	}
	must(t, e.m.SetSettings(e.task, Settings{Model: "gpt-fake-mini", Effort: "low"}))
	if outcome(t, e.turn(t, "again", nil)) != "completed" {
		t.Fatal("second turn")
	}
	starts := turnStarts(t, e.log)
	if len(starts) != 2 {
		t.Fatalf("turn/start requests: %v", starts)
	}
	if _, ok := starts[0]["model"]; ok {
		t.Errorf("default turn named a model: %v", starts[0])
	}
	if _, ok := starts[0]["effort"]; ok {
		t.Errorf("default turn named an effort: %v", starts[0])
	}
	if starts[1]["model"] != "gpt-fake-mini" || starts[1]["effort"] != "low" {
		t.Errorf("second turn: %v", starts[1])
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
