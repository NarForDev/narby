package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/ipc"
)

// listedProvider reports fixed models, or err.
type listedProvider struct {
	models []agent.Model
	err    error
}

func (listedProvider) Name() string { return "test" }
func (listedProvider) Open(context.Context, string, agent.Handler) (agent.Run, error) {
	return nil, errors.New("not runnable")
}
func (p listedProvider) Models(context.Context) ([]agent.Model, error) { return p.models, p.err }

func TestCheckSettings(t *testing.T) {
	p := listedProvider{models: []agent.Model{
		{ID: "big", Default: true, Efforts: []string{"low", "high"}},
		{ID: "chatty", Efforts: []string{"low"}, Personalities: []string{"friendly"}},
	}}
	for _, ok := range []agent.Settings{{}, {Model: "big"}, {Effort: "high"}, {Model: "chatty", Effort: "low", Personality: "friendly"}} {
		if err := checkSettings(context.Background(), p, ok); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for s, want := range map[agent.Settings]string{
		{Model: "tiny"}:                     "choose one of: big, chatty",
		{Effort: "medium"}:                  "the default model (big) does not accept effort \"medium\"; choose one of: low, high",
		{Model: "chatty", Effort: "high"}:   "choose one of: low",
		{Personality: "friendly"}:           "personality \"friendly\"; it offers none",
		{Model: "chatty", Personality: "x"}: "choose one of: friendly",
	} {
		err := checkSettings(context.Background(), p, s)
		var ipcErr *ipc.Error
		if !errors.As(err, &ipcErr) || ipcErr.Code != "bad_request" || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", s, err, want)
		}
	}
	unlisted := listedProvider{err: errors.ErrUnsupported}
	if err := checkSettings(context.Background(), unlisted, agent.Settings{Model: "any", Effort: "x"}); err != nil {
		t.Errorf("unlisted provider: %v", err)
	}
	broken := listedProvider{err: errors.New("offline")}
	if err := checkSettings(context.Background(), broken, agent.Settings{Model: "any"}); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("failed listing: %v", err)
	}
}

// TestOllamaModelWithoutTagIsStoredTagged: Ollama lists "llama3:latest"
// and runs it for "llama3", so "llama3" is accepted and stored as listed.
func TestOllamaModelWithoutTagIsStoredTagged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"models":[{"name":"llama3:latest","model":"llama3:latest"},{"name":"qwen3:8b","model":"qwen3:8b"}]}`))
	}))
	defer srv.Close()
	p := agent.Ollama(srv.URL, t.TempDir())
	s := &supervisor{ops: context.Background()}
	for in, want := range map[string]string{" llama3 ": "llama3:latest", "llama3:latest": "llama3:latest", "qwen3:8b": "qwen3:8b"} {
		if got, err := s.validSettings(p, agent.Settings{Model: in}); err != nil || got.Model != want {
			t.Errorf("%q: %+v %v, want %q", in, got, err, want)
		}
	}
	if _, err := s.validSettings(p, agent.Settings{Model: "qwen3"}); errCode(err) != "bad_request" { // only qwen3:8b is installed
		t.Errorf("qwen3: %v", err)
	}
}

func TestSettingsOverIPC(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{LogFile: log}))

	var all []ProviderModels
	must(t, call(t, dir, "provider.models", modelsParams{}, &all))
	// Ollama is not running (the test points it at a closed port): its row
	// says so instead of failing the listing.
	if len(all) != 3 || all[0].Provider != "codex" || !all[0].Listed || len(all[0].Models) != 2 ||
		all[1].Provider != "claude" || all[1].Listed || all[1].Error != "" ||
		all[2].Provider != "ollama" || all[2].Listed || all[2].Error == "" {
		t.Fatalf("models: %+v", all)
	}
	if err := call(t, dir, "provider.models", modelsParams{Provider: "gpt"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("unknown provider: %v", err)
	}

	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	if err := call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix", Settings: agent.Settings{Model: "gpt-9"}}, nil); errCode(err) != "bad_request" {
		t.Fatalf("unknown model on create: %v", err)
	}
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix", Settings: agent.Settings{Model: "gpt-fake-mini"}}, &task))
	if task.Settings == nil || task.Settings.Provider != "codex" || task.Settings.Model != "gpt-fake-mini" {
		t.Fatalf("created: %+v", task.Settings)
	}

	effort := "low"
	var got TaskSettings
	must(t, call(t, dir, "task.settings.set", settingsSetParams{Task: task.ID, Effort: &effort}, &got))
	if got.Model != "gpt-fake-mini" || got.Effort != "low" {
		t.Fatalf("set effort kept model? %+v", got)
	}
	high := "high" // gpt-fake-mini accepts low and medium
	if err := call(t, dir, "task.settings.set", settingsSetParams{Task: task.ID, Effort: &high}, nil); errCode(err) != "bad_request" ||
		!strings.Contains(err.Error(), "low, medium") {
		t.Fatalf("bad effort: %v", err)
	}
	friendly := "friendly"
	if err := call(t, dir, "task.settings.set", settingsSetParams{Task: task.ID, Personality: &friendly}, nil); errCode(err) != "not_found" {
		t.Fatalf("personality: %v", err)
	}
	must(t, call(t, dir, "task.settings", taskParams{Task: task.ID}, &got))
	if got != (TaskSettings{Task: task.ID, Provider: "codex", Settings: agent.Settings{Model: "gpt-fake-mini", Effort: "low"}}) {
		t.Fatalf("refused changes were kept: %+v", got)
	}

	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "hello"}, nil))
	if out := latestTurn(t, dir, task.ID); !strings.Contains(out, "turn.completed") {
		t.Fatalf("turn: %s", out)
	}
	var asked map[string]any
	for _, l := range codextest.ReadLog(t, log) {
		if l.Method == "turn/start" {
			must(t, json.Unmarshal(l.Params, &asked))
		}
	}
	if asked["model"] != "gpt-fake-mini" || asked["effort"] != "low" {
		t.Fatalf("turn/start asked for %v", asked)
	}

	empty := ""
	must(t, call(t, dir, "task.settings.set", settingsSetParams{Task: task.ID, Model: &empty, Effort: &empty}, &got))
	if got.Settings != (agent.Settings{}) {
		t.Fatalf("reset: %+v", got)
	}
}
