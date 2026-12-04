package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/store"
)

// modelProvider lists models but runs no turns; models nil means it cannot
// list them.
type modelProvider struct {
	name   string
	models []agent.Model
}

func (p modelProvider) Name() string { return p.name }

func (p modelProvider) Models(context.Context) ([]agent.Model, error) {
	if p.models == nil {
		return nil, errors.ErrUnsupported
	}
	return p.models, nil
}

func (modelProvider) Open(context.Context, string, agent.Handler) (agent.Run, error) {
	return nil, errors.New("no turns in this test")
}

// countingProvider is a modelProvider that counts how often it lists models.
type countingProvider struct {
	modelProvider
	calls *atomic.Int32
}

func (p countingProvider) Models(ctx context.Context) ([]agent.Model, error) {
	p.calls.Add(1)
	return p.modelProvider.Models(ctx)
}

// TestPresetImportListsModelsOncePerProvider: listing Codex's models starts
// an app-server, so an import asks each provider once, not once per preset.
func TestPresetImportListsModelsOncePerProvider(t *testing.T) {
	dir := stateDir(t)
	var fakeCalls, otherCalls atomic.Int32
	fake := countingProvider{modelProvider{name: "fake", models: []agent.Model{
		{ID: "small", Default: true, Efforts: []string{"low", "high"}}, {ID: "big", Efforts: []string{"high"}},
	}}, &fakeCalls}
	other := countingProvider{modelProvider{name: "other", models: []agent.Model{{ID: "m", Default: true}}}, &otherCalls}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Config{Dir: dir, Version: "test", Providers: []agent.Provider{fake, other}}) }()
	t.Cleanup(func() { cancel(); <-done })
	status(t, dir, func() error { return nil })

	data := `{"version": 1, "presets": [
		{"name": "a", "provider": "fake", "effort": "low"},
		{"name": "b", "provider": "fake", "model": "big", "effort": "high"},
		{"name": "c", "provider": "fake", "model": "small"},
		{"name": "d", "provider": "other", "model": "m"},
		{"name": "e", "provider": "other", "model": "m"}]}`
	must(t, call(t, dir, "preset.import", presetParams{Data: data}, nil))
	if fakeCalls.Load() != 1 || otherCalls.Load() != 1 {
		t.Fatalf("models listed %d times for fake and %d for other; want once each", fakeCalls.Load(), otherCalls.Load())
	}
	// Each later check lists afresh: the memo lasts one import.
	must(t, call(t, dir, "preset.add", presetParams{Preset: store.Preset{Name: "f", Provider: "fake", Settings: store.Settings{Model: "big"}}}, nil))
	if fakeCalls.Load() != 2 {
		t.Fatalf("add after import listed models %d times in all", fakeCalls.Load())
	}
}

func serveWithModels(t *testing.T, dir string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	fake := modelProvider{name: "fake", models: []agent.Model{
		{ID: "small", Default: true, Efforts: []string{"low", "high"}},
		{ID: "big", Efforts: []string{"high"}, Personalities: []string{"terse"}},
	}}
	cfg := Config{Dir: dir, Version: "test", Providers: []agent.Provider{fake, modelProvider{name: "open"}}}
	go func() { done <- Run(ctx, cfg) }()
	t.Cleanup(func() { cancel(); <-done })
	status(t, dir, func() error { return nil })
}

func TestPresetsOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithModels(t, dir)
	add := func(p store.Preset) error { return call(t, dir, "preset.add", presetParams{Preset: p}, nil) }
	must(t, add(store.Preset{Name: "quick", Provider: "fake", Settings: store.Settings{Effort: "low"}, Description: "small fixes"}))
	must(t, add(store.Preset{Name: "deep", Provider: "fake", Settings: store.Settings{Model: "big", Effort: "high", Personality: "terse"}}))
	must(t, add(store.Preset{Name: "any", Provider: "open", Settings: store.Settings{Model: "whatever", Effort: "max"}}))
	for name, c := range map[string]struct {
		p    store.Preset
		code string
		want string
	}{
		"duplicate":           {store.Preset{Name: "quick", Provider: "fake"}, "conflict", "already exists"},
		"bad name":            {store.Preset{Name: "-x", Provider: "fake"}, "bad_request", "invalid preset name"},
		"unknown provider":    {store.Preset{Name: "x", Provider: "gpt"}, "bad_request", "use fake or open"},
		"unknown model":       {store.Preset{Name: "x", Provider: "fake", Settings: store.Settings{Model: "huge"}}, "bad_request", "choose one of: small, big"},
		"effort of default":   {store.Preset{Name: "x", Provider: "fake", Settings: store.Settings{Effort: "max"}}, "bad_request", "choose one of: low, high"},
		"effort of model":     {store.Preset{Name: "x", Provider: "fake", Settings: store.Settings{Model: "big", Effort: "low"}}, "bad_request", "choose one of: high"},
		"no personalities":    {store.Preset{Name: "x", Provider: "fake", Settings: store.Settings{Personality: "terse"}}, "bad_request", "it offers none"},
		"multiline describes": {store.Preset{Name: "x", Provider: "fake", Description: "a\nb"}, "bad_request", "one line"},
	} {
		if err := add(c.p); errCode(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %s containing %q", name, err, c.code, c.want)
		}
	}
	var list []store.Preset
	must(t, call(t, dir, "preset.list", nil, &list))
	if len(list) != 3 || list[0].Name != "any" || list[2].Description != "small fixes" {
		t.Fatalf("list: %+v", list)
	}

	// Applying a preset sets the task's settings; the provider must match.
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task)) // uses fake, the default
	must(t, call(t, dir, "preset.apply", presetParams{Preset: store.Preset{Name: "deep"}, Task: task.ID}, nil))
	if err := call(t, dir, "preset.apply", presetParams{Preset: store.Preset{Name: "any"}, Task: task.ID}, nil); errCode(err) != "bad_request" || !strings.Contains(err.Error(), "keeps its agent") {
		t.Fatalf("apply for another provider: %v", err)
	}
	if err := call(t, dir, "preset.apply", presetParams{Preset: store.Preset{Name: "deep"}, Task: 99}, nil); errCode(err) != "not_found" {
		t.Fatalf("apply to a missing task: %v", err)
	}
	// task.create with a preset chooses the provider and settings.
	var other TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Other", Preset: "any"}, &other))
	if err := call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "X", Preset: "any", Provider: "fake"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("preset with another provider: %v", err)
	}
	if err := call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "X", Preset: "nope"}, nil); errCode(err) != "not_found" {
		t.Fatalf("missing preset: %v", err)
	}
	must(t, call(t, dir, "preset.remove", presetParams{Preset: store.Preset{Name: "any"}}, nil))
	if err := call(t, dir, "preset.show", presetParams{Preset: store.Preset{Name: "any"}}, nil); errCode(err) != "not_found" {
		t.Fatalf("show after removal: %v", err)
	}

	db, err := store.Open(filepath.Join(dir, "narby.db"))
	must(t, err)
	defer db.Close()
	for id, want := range map[int64]store.Session{
		task.ID:  {Provider: "fake", Settings: store.Settings{Model: "big", Effort: "high", Personality: "terse"}},
		other.ID: {Provider: "open", Settings: store.Settings{Model: "whatever", Effort: "max"}},
	} {
		rec, err := db.Session(id, "fake", time.Now())
		if err != nil || rec.Provider != want.Provider || rec.Settings != want.Settings {
			t.Errorf("task %d session %+v %v, want %+v", id, rec, err, want)
		}
	}
}

func TestPresetExportImport(t *testing.T) {
	dir := stateDir(t)
	serveWithModels(t, dir)
	quick := store.Preset{Name: "quick", Provider: "fake", Settings: store.Settings{Effort: "low"}}
	must(t, call(t, dir, "preset.add", presetParams{Preset: quick}, nil))

	var raw json.RawMessage
	must(t, call(t, dir, "preset.export", presetParams{}, &raw))
	var exported map[string]any
	must(t, json.Unmarshal(raw, &exported))
	entry := exported["presets"].([]any)[0].(map[string]any)
	var keys []string
	for k := range entry {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if exported["version"] != 1.0 || len(exported) != 2 || strings.Join(keys, ",") != "description,effort,model,name,personality,provider" {
		t.Fatalf("export has unexpected fields: %s", raw)
	}
	var twice PresetFile
	must(t, call(t, dir, "preset.export", presetParams{Names: []string{"quick", "quick"}}, &twice))
	if len(twice.Presets) != 1 {
		t.Fatalf("a name given twice is exported twice: %+v", twice)
	}
	if err := call(t, dir, "preset.export", presetParams{Names: []string{"quick", "nope"}}, nil); errCode(err) != "not_found" {
		t.Fatalf("export of a missing preset: %v", err)
	}

	imp := func(data string, replace bool) error {
		return call(t, dir, "preset.import", presetParams{Data: data, Replace: replace}, nil)
	}
	for name, c := range map[string]struct{ data, code, want string }{
		"no version":       {`{"presets": []}`, "bad_request", `missing "version"`},
		"newer version":    {`{"version": 2, "presets": []}`, "bad_request", "unsupported version 2"},
		"unknown field":    {`{"version": 1, "presets": [{"name": "x", "provider": "fake", "token": "secret"}]}`, "bad_request", "unknown field"},
		"unknown top":      {`{"version": 1, "presets": [], "auth": {}}`, "bad_request", "unknown field"},
		"no presets":       {`{"version": 1}`, "bad_request", `missing "presets"`},
		"too large":        {`{"version": 1, "presets": []}` + strings.Repeat(" ", MaxPresetFile), "bad_request", "too large"},
		"not JSON":         {`{`, "bad_request", "invalid JSON"},
		"twice":            {`{"version": 1, "presets": [{"name": "a", "provider": "fake"}, {"name": "a", "provider": "fake"}]}`, "bad_request", "appears twice"},
		"unknown provider": {`{"version": 1, "presets": [{"name": "a", "provider": "fake"}, {"name": "b", "provider": "gpt"}]}`, "bad_request", "unknown provider"},
		"bad settings":     {`{"version": 1, "presets": [{"name": "a", "provider": "fake"}, {"name": "b", "provider": "fake", "model": "huge"}]}`, "bad_request", "no model"},
		"conflict":         {`{"version": 1, "presets": [{"name": "a", "provider": "fake"}, {"name": "quick", "provider": "open"}]}`, "conflict", "nothing was imported"},
	} {
		if err := imp(c.data, false); errCode(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %s containing %q", name, err, c.code, c.want)
		}
	}
	var list []store.Preset
	must(t, call(t, dir, "preset.list", nil, &list))
	if len(list) != 1 || list[0] != quick {
		t.Fatalf("failed imports changed presets: %+v", list)
	}

	must(t, imp(`{"version": 1, "presets": [{"name": "a", "provider": "fake"}, {"name": "quick", "provider": "open"}]}`, true))
	must(t, call(t, dir, "preset.list", nil, &list))
	if len(list) != 2 || list[0].Name != "a" || list[1].Provider != "open" {
		t.Fatalf("after replace: %+v", list)
	}
	// What export writes, import reads back.
	must(t, call(t, dir, "preset.export", presetParams{Names: []string{"a"}}, &raw))
	must(t, call(t, dir, "preset.remove", presetParams{Preset: store.Preset{Name: "a"}}, nil))
	must(t, imp(string(raw), false))
}

// TestPresetWithAPersonalityProfileRoundTrips: import checks presets through
// a wrapper that lists models once, which must still let the wrapped
// provider take personality profiles.
func TestPresetWithAPersonalityProfileRoundTrips(t *testing.T) {
	dir := stateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Dir: dir, Version: "test", Providers: []agent.Provider{agent.Claude(nil)}})
	}()
	t.Cleanup(func() { cancel(); <-done })
	status(t, dir, func() error { return nil })

	must(t, call(t, dir, "personality.add", personalityParams{Name: "terse", Instructions: "Answer briefly."}, nil))
	preset := store.Preset{Name: "brief", Provider: "claude", Settings: store.Settings{Effort: "high", Personality: "terse"}}
	must(t, call(t, dir, "preset.add", presetParams{Preset: preset}, nil))
	var raw json.RawMessage
	must(t, call(t, dir, "preset.export", presetParams{}, &raw))
	must(t, call(t, dir, "preset.remove", presetParams{Preset: store.Preset{Name: "brief"}}, nil))
	must(t, call(t, dir, "preset.import", presetParams{Data: string(raw)}, nil))
	var got store.Preset
	must(t, call(t, dir, "preset.show", presetParams{Preset: store.Preset{Name: "brief"}}, &got))
	if got != preset {
		t.Fatalf("imported %+v, want %+v", got, preset)
	}

	// A preset naming a profile this narby does not have is refused as such.
	must(t, call(t, dir, "preset.remove", presetParams{Preset: store.Preset{Name: "brief"}}, nil))
	must(t, call(t, dir, "personality.remove", personalityParams{Name: "terse"}, nil))
	err := call(t, dir, "preset.import", presetParams{Data: string(raw)}, nil)
	if errCode(err) != "not_found" || !strings.Contains(err.Error(), `personality profile "terse" not found`) {
		t.Fatalf("import naming a missing profile: %v", err)
	}
}
