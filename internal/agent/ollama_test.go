package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/ollama"
	"github.com/NarForDev/narby/internal/store"
)

const fakeCommand = "narby-fake-command"

// fakeCommandMain makes the test binary, run as [binary fakeCommand code],
// print a line and exit with code: a command for run_command tests.
func fakeCommandMain() {
	if len(os.Args) == 3 && os.Args[1] == fakeCommand {
		code, _ := strconv.Atoi(os.Args[2])
		fmt.Println("fake output")
		os.Exit(code)
	}
}

// fakeOllama is a scripted Ollama server. script answers the round'th chat
// request of the test (from 0) by writing chunks.
type fakeOllama struct {
	srv    *httptest.Server
	models []string
	script func(w http.ResponseWriter, r *http.Request, round int, req ollama.ChatRequest)

	mu       sync.Mutex
	requests []ollama.ChatRequest
}

func newFakeOllama(t *testing.T, script func(w http.ResponseWriter, r *http.Request, round int, req ollama.ChatRequest)) *fakeOllama {
	f := &fakeOllama{models: []string{"llama3.2:latest", "qwen3:8b"}, script: script}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			var list []map[string]string
			for _, m := range f.models {
				list = append(list, map[string]string{"name": m, "model": m})
			}
			json.NewEncoder(w).Encode(map[string]any{"models": list})
		case "/api/chat":
			var req ollama.ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			round := len(f.requests)
			f.requests = append(f.requests, req)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/x-ndjson")
			f.script(w, r, round, req)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOllama) request(t *testing.T, i int) ollama.ChatRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.requests) {
		t.Fatalf("only %d requests", len(f.requests))
	}
	return f.requests[i]
}

// toolResults are the tool messages of the request, in order.
func (f *fakeOllama) toolResults(t *testing.T, i int) []string {
	t.Helper()
	var out []string
	for _, m := range f.request(t, i).Messages {
		if m.Role == "tool" {
			out = append(out, m.Content)
		}
	}
	return out
}

func send(w http.ResponseWriter, chunks ...any) {
	for _, c := range chunks {
		data, _ := json.Marshal(c)
		w.Write(append(data, '\n'))
		w.(http.Flusher).Flush()
	}
}

func say(text string) any {
	return map[string]any{"model": "llama3.2", "message": map[string]any{"role": "assistant", "content": text}, "done": false}
}

func finished() any {
	return map[string]any{"message": map[string]any{"role": "assistant", "content": ""}, "done": true, "done_reason": "stop"}
}

func callTool(name string, args any) any {
	return map[string]any{"message": map[string]any{"role": "assistant", "content": "",
		"tool_calls": []any{map[string]any{"function": map[string]any{"index": 0, "name": name, "arguments": args}}}}, "done": false}
}

// toolsThen answers round i with calls[i] and, after the calls, with text.
func toolsThen(text string, calls ...any) func(http.ResponseWriter, *http.Request, int, ollama.ChatRequest) {
	return func(w http.ResponseWriter, _ *http.Request, round int, _ ollama.ChatRequest) {
		if round < len(calls) {
			send(w, calls[round], finished())
			return
		}
		send(w, say(text), finished())
	}
}

// setupOllama is setup with Ollama as the only provider, its model chosen.
func setupOllama(t *testing.T, f *fakeOllama, settings Settings) *env {
	e := setupEnv(t)
	e.m.cfg.Providers = []Provider{Ollama(f.srv.URL, filepath.Join(t.TempDir(), "ollama"))}
	must(t, e.m.SetSettings(e.task, settings))
	return e
}

func setupEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "narby.db"))
	must(t, err)
	e := &env{store: st, cwd: t.TempDir()}
	p, err := st.AddProject("repo", e.cwd, time.Now())
	must(t, err)
	e.task, err = st.CreateTask(p.ID, "Fix", "fix", store.Goal{}, time.Now())
	must(t, err)
	ops, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.m = New(Config{Store: st, Ops: ops, Track: func() func() { e.busy.Add(1); return func() { e.busy.Add(-1) } }})
	t.Cleanup(func() { cancel(); e.m.Wait(); st.Close() })
	return e
}

var llama = Settings{Model: "llama3.2"}

func lastError(t *testing.T, events []store.Event) string {
	return field[string](t, events[len(events)-1], "error")
}

func TestOllamaTurnStreamsAndContinuesItsConversation(t *testing.T) {
	f := newFakeOllama(t, func(w http.ResponseWriter, _ *http.Request, round int, _ ollama.ChatRequest) {
		send(w, say("Hel"), say("lo"), finished())
	})
	e := setupOllama(t, f, llama)
	events := e.turn(t, "hello", nil)
	if got := types(events); got != "turn.started delta delta message turn.completed" || outcome(t, events) != "completed" {
		t.Fatalf("events: %s", got)
	}
	if msg, _ := find(events, "message"); field[string](t, msg, "text") != "Hello" {
		t.Fatalf("message: %s", msg.Data)
	}
	rec, err := e.store.Session(e.task, "ollama", time.Now())
	if err != nil || rec.Provider != "ollama" || !ollamaThread.MatchString(rec.ThreadID) {
		t.Fatalf("session %+v %v", rec, err)
	}
	req := f.request(t, 0)
	if req.Model != "llama3.2" || !req.Stream || len(req.Tools) != 4 || req.Messages[0].Role != "system" || req.Messages[1].Content != "hello" {
		t.Fatalf("request: %+v", req)
	}

	if outcome(t, e.turn(t, "again", nil)) != "completed" {
		t.Fatal("second turn")
	}
	var said []string
	for _, m := range f.request(t, 1).Messages[1:] {
		said = append(said, m.Role+":"+m.Content)
	}
	if strings.Join(said, "|") != "user:hello|assistant:Hello|user:again" {
		t.Fatalf("second request: %q", said)
	}
	after, _ := e.store.Session(e.task, "ollama", time.Now())
	if after.ThreadID != rec.ThreadID {
		t.Fatalf("thread changed: %s -> %s", rec.ThreadID, after.ThreadID)
	}
}

func TestOllamaWritesWithVersionChecks(t *testing.T) {
	hash := digest([]byte("a\nb\n"))
	f := newFakeOllama(t, nil)
	f.script = func(w http.ResponseWriter, _ *http.Request, round int, req ollama.ChatRequest) {
		switch round {
		case 0:
			send(w, callTool("write_file", map[string]string{"path": "pkg/new.go", "content": "a\nb\n"}), finished())
		case 1:
			send(w, callTool("read_file", map[string]string{"path": "pkg/new.go"}), finished())
		case 2:
			send(w, callTool("write_file", map[string]string{"path": "pkg/new.go", "content": "a\nc\n", "sha256": "0000"}), finished())
		case 3:
			send(w, callTool("write_file", map[string]string{"path": "pkg/new.go", "content": "a\nc\n"}), finished())
		case 4:
			send(w, callTool("write_file", map[string]string{"path": "pkg/new.go", "content": "a\nc\n", "sha256": hash}), finished())
		default:
			send(w, say("Done."), finished())
		}
	}
	e := setupOllama(t, f, llama)
	events := e.turn(t, "write it", nil)
	if outcome(t, events) != "completed" {
		t.Fatalf("events: %s %s", types(events), events[len(events)-1].Data)
	}
	data, err := os.ReadFile(filepath.Join(e.cwd, "pkg", "new.go"))
	if err != nil || string(data) != "a\nc\n" {
		t.Fatalf("file %q %v", data, err)
	}
	results := f.toolResults(t, 5)
	for i, want := range []string{`"written":"add"`, `"sha256":"` + hash, "has changed", "already exists", `"written":"update"`} {
		if !strings.Contains(results[i], want) {
			t.Errorf("result %d %q lacks %q", i, results[i], want)
		}
	}
	var changes []store.Event
	for _, ev := range events {
		if ev.Type == "file_change" {
			changes = append(changes, ev)
		}
	}
	if len(changes) != 2 {
		t.Fatalf("file changes: %s", types(events))
	}
	type change struct{ Path, Kind, Diff string }
	first := field[[]change](t, changes[0], "changes")[0]
	second := field[[]change](t, changes[1], "changes")[0]
	if first.Path != "pkg/new.go" || first.Kind != "add" || second.Kind != "update" || !strings.Contains(second.Diff, "-b\n+c") {
		t.Fatalf("changes: %+v %+v", first, second)
	}
}

func TestOllamaCommandsNeedApproval(t *testing.T) {
	for _, c := range []struct{ decision, outcome, result string }{
		{"accept", "completed", `"exit_code":3`},
		{"decline", "completed", "declined"},
		{"cancel", "interrupted", ""},
	} {
		t.Run(c.decision, func(t *testing.T) {
			f := newFakeOllama(t, toolsThen("Ran it.",
				callTool("run_command", map[string]any{"argv": []string{os.Args[0], fakeCommand, "3"}, "reason": "check"})))
			e := setupOllama(t, f, llama)
			events := e.turn(t, "run it", func(id int64) {
				if _, err := e.m.Decide(id, c.decision); err != nil {
					t.Error(err)
				}
			})
			if outcome(t, events) != c.outcome {
				t.Fatalf("events: %s %s", types(events), events[len(events)-1].Data)
			}
			approval, _ := find(events, "approval")
			if field[string](t, approval, "kind") != "command" || !strings.Contains(field[string](t, approval, "detail"), fakeCommand+" 3") ||
				field[string](t, approval, "reason") != "check" || field[string](t, approval, "cwd") != e.cwd {
				t.Fatalf("approval: %s", approval.Data)
			}
			result, _ := find(events, "command")
			if c.decision == "accept" {
				if field[int](t, result, "exit_code") != 3 || !strings.Contains(field[string](t, result, "output"), "fake output") {
					t.Fatalf("command: %s", result.Data)
				}
			} else if field[string](t, result, "status") != "declined" {
				t.Fatalf("command: %s", result.Data)
			}
			if c.result != "" && !strings.Contains(f.toolResults(t, 1)[0], c.result) {
				t.Fatalf("tool result: %q", f.toolResults(t, 1))
			}
		})
	}
}

func TestOllamaLoopLimit(t *testing.T) {
	defer func(n int) { ollamaMaxRounds = n }(ollamaMaxRounds)
	ollamaMaxRounds = 3
	f := newFakeOllama(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ ollama.ChatRequest) {
		send(w, callTool("list_dir", map[string]string{"path": "."}), finished())
	})
	e := setupOllama(t, f, llama)
	events := e.turn(t, "loop", nil)
	if outcome(t, events) != "failed" || !strings.Contains(lastError(t, events), "3 rounds") {
		t.Fatalf("events: %s %s", types(events), events[len(events)-1].Data)
	}
	f.request(t, 2)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 3 {
		t.Fatalf("%d requests", len(f.requests))
	}
}

func TestOllamaFailures(t *testing.T) {
	ok := func(w http.ResponseWriter, _ *http.Request, _ int, _ ollama.ChatRequest) {
		send(w, say("hi"), finished())
	}
	for _, c := range []struct {
		name     string
		settings Settings
		script   func(http.ResponseWriter, *http.Request, int, ollama.ChatRequest)
		down     bool
		want     string
	}{
		{"no model", Settings{}, ok, false, "no default model"},
		{"effort", Settings{Model: "llama3.2", Effort: "high"}, ok, false, "not supported"},
		{"unknown model", Settings{Model: "mistral"}, ok, false, `no model "mistral"`},
		{"server down", llama, ok, true, "cannot reach Ollama"},
		{"http error", llama, func(w http.ResponseWriter, _ *http.Request, _ int, _ ollama.ChatRequest) {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":"out of memory"}`))
		}, false, "out of memory"},
		{"stream error", llama, func(w http.ResponseWriter, _ *http.Request, _ int, _ ollama.ChatRequest) {
			send(w, say("par"), map[string]string{"error": "model crashed"})
		}, false, "model crashed"},
		{"cut short", llama, func(w http.ResponseWriter, _ *http.Request, _ int, _ ollama.ChatRequest) {
			send(w, say("par"))
		}, false, "ended before it was done"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeOllama(t, c.script)
			e := setupOllama(t, f, c.settings)
			if c.down {
				f.srv.Close()
			}
			events := e.turn(t, "hello", nil)
			if outcome(t, events) != "failed" || !strings.Contains(lastError(t, events), c.want) {
				t.Fatalf("events: %s %s", types(events), events[len(events)-1].Data)
			}
		})
	}
}

func TestOllamaStopInterruptsAndSteerIsRefused(t *testing.T) {
	f := newFakeOllama(t, func(w http.ResponseWriter, r *http.Request, round int, _ ollama.ChatRequest) {
		if round > 0 {
			send(w, say("hi"), finished())
			return
		}
		send(w, say("thinking…"))
		<-r.Context().Done()
	})
	e := setupOllama(t, f, llama)
	started, err := e.m.Start(e.task, e.cwd, "wait for me")
	must(t, err)
	type stopped struct {
		steer error
		state string
	}
	done := make(chan stopped, 1)
	var events []store.Event
	var once sync.Once
	must(t, e.m.Follow(context.Background(), e.task, started.After, func(ev store.Event) error {
		events = append(events, ev)
		if ev.Type == "delta" {
			once.Do(func() {
				go func() {
					steer := e.m.Steer(e.task, "also this")
					state, _ := e.m.Stop(e.task)
					done <- stopped{steer, state}
				}()
			})
		}
		return nil
	}))
	r := <-done
	e.m.Wait()
	if !errors.Is(r.steer, ErrConflict) || !strings.Contains(r.steer.Error(), "queue") {
		t.Fatalf("steer: %v", r.steer)
	}
	if r.state != "interrupted" || outcome(t, events) != "interrupted" || lastError(t, events) != "" || e.busy.Load() != 0 {
		t.Fatalf("stop %q: %s %s", r.state, types(events), events[len(events)-1].Data)
	}
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("the next turn did not run")
	}
}

func TestOllamaModels(t *testing.T) {
	f := newFakeOllama(t, nil)
	models, err := Ollama(f.srv.URL, t.TempDir()).Models(context.Background())
	if err != nil || len(models) != 2 || models[0].ID != "llama3.2:latest" || models[0].Default || len(models[0].Efforts) != 0 {
		t.Fatalf("models %+v %v", models, err)
	}
	f.srv.Close()
	if _, err := Ollama(f.srv.URL, t.TempDir()).Models(context.Background()); !errors.Is(err, ErrUnavailable) ||
		!strings.HasPrefix(err.Error(), "cannot reach Ollama at "+f.srv.URL) {
		t.Fatalf("down: %v", err)
	}
}

// TestOllamaNormalizesUntaggedModels: Ollama runs "llama3" as
// "llama3:latest" and lists only the latter, so that is what is checked.
func TestOllamaNormalizesUntaggedModels(t *testing.T) {
	p := Ollama("http://127.0.0.1:1", t.TempDir()).(SettingsNormalizer)
	for in, want := range map[string]string{
		"":                       "",
		"llama3":                 "llama3:latest",
		"qwen3:8b":               "qwen3:8b",
		"hf.co/user/repo":        "hf.co/user/repo:latest",
		"localhost:5000/m":       "localhost:5000/m:latest",
		"localhost:5000/m:q4":    "localhost:5000/m:q4",
		"registry.example/ns/m2": "registry.example/ns/m2:latest",
	} {
		if got := p.NormalizeSettings(Settings{Model: in, Effort: "x"}); got.Model != want || got.Effort != "x" {
			t.Errorf("%q: %+v, want model %q", in, got, want)
		}
	}
}

// TestOllamaForgetDeletesHistory: a deleted conversation's history, which
// holds file contents, does not outlive it.
func TestOllamaForgetDeletesHistory(t *testing.T) {
	dir := t.TempDir()
	p := Ollama("http://127.0.0.1:1", dir).(Forgetter)
	thread := "ollama-0123456789abcdef"
	path := filepath.Join(dir, thread+".json")
	other := filepath.Join(dir, "ollama-fedcba9876543210.json")
	must(t, os.WriteFile(path, []byte("[]"), 0o600))
	must(t, os.WriteFile(other, []byte("[]"), 0o600))
	must(t, p.Forget(thread))
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("history kept: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("another thread's history deleted: %v", err)
	}
	must(t, p.Forget(thread))            // already gone
	must(t, p.Forget("../"+thread))      // not a thread name: nothing to delete
	must(t, p.Forget("thread-of-codex")) // another provider's
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("history deleted by a bad name: %v", err)
	}
}

// recorder is a Handler that keeps events and declines approvals.
type recorder struct {
	mu     sync.Mutex
	events []string
}

func (h *recorder) Event(typ string, data any) {
	raw, _ := json.Marshal(data)
	h.mu.Lock()
	h.events = append(h.events, typ+" "+string(raw))
	h.mu.Unlock()
}
func (h *recorder) Delta(string, string) {}
func (h *recorder) StepDelta(typ, itemID, text string) {
	h.Event(typ, map[string]string{"item_id": itemID, "text": text})
}
func (h *recorder) Thread(string)                         {}
func (h *recorder) Approval(string, ApprovalRequest) bool { return false }
func (h *recorder) Resolved(string)                       {}
func (h *recorder) Done(string, string)                   {}

func openRun(t *testing.T, cwd string) *ollamaRun {
	t.Helper()
	run, err := Ollama("http://127.0.0.1:1", t.TempDir()).Open(context.Background(), cwd, &recorder{})
	must(t, err)
	t.Cleanup(run.Close)
	return run.(*ollamaRun)
}

func call(t *testing.T, r *ollamaRun, name string, args any) string {
	t.Helper()
	raw, _ := json.Marshal(args)
	result, _ := r.call("item", ollama.FunctionCall{Name: name, Arguments: raw})
	return result
}

func TestOllamaToolsStayInTheWorktree(t *testing.T) {
	parent := t.TempDir()
	cwd := filepath.Join(parent, "wt")
	must(t, os.MkdirAll(filepath.Join(cwd, ".git"), 0o755))
	must(t, os.WriteFile(filepath.Join(parent, "secret.txt"), []byte("secret"), 0o644))
	must(t, os.WriteFile(filepath.Join(cwd, "ok.txt"), []byte("fine"), 0o644))
	r := openRun(t, cwd)

	for _, c := range []struct {
		name string
		args map[string]string
		want string
	}{
		{"read_file", map[string]string{"path": "ok.txt"}, `"content":"fine"`},
		{"read_file", map[string]string{"path": "../secret.txt"}, "outside"},
		{"read_file", map[string]string{"path": filepath.Join(parent, "secret.txt")}, "outside"},
		{"write_file", map[string]string{"path": "../escape.txt", "content": "x"}, "outside"},
		{"write_file", map[string]string{"path": ".git/config", "content": "x"}, ".git"},
		{"write_file", map[string]string{"path": "sub/.GIT/hooks/pre-commit", "content": "x"}, ".git"},
		{"read_file", map[string]string{"path": "vendor/mod/.git/config"}, ".git"},
		{"write_file", map[string]string{"path": ".", "content": "x"}, "needs a file path"},
		{"list_dir", map[string]string{"path": ".."}, "outside"},
		{"list_dir", map[string]string{}, `"entries":["ok.txt"]`},
		{"list_dir", map[string]string{"path": cwd}, `"entries":["ok.txt"]`},
		{"delete_file", map[string]string{"path": "ok.txt"}, "no tool"},
	} {
		if got := call(t, r, c.name, c.args); !strings.Contains(got, c.want) {
			t.Errorf("%s %v = %s, want %q", c.name, c.args, got, c.want)
		}
	}
	if _, err := os.Stat(filepath.Join(parent, "escape.txt")); err == nil {
		t.Fatal("wrote outside the worktree")
	}
	if runtime.GOOS == "windows" {
		for _, p := range []string{"ok.txt:ads", "C:foo.txt", "ok.txt::$DATA"} {
			if got := call(t, r, "write_file", map[string]string{"path": p, "content": "x"}); !strings.HasPrefix(got, "error:") {
				t.Errorf("write %s: %s", p, got)
			}
		}
		if data, _ := os.ReadFile(filepath.Join(cwd, "ok.txt")); string(data) != "fine" {
			t.Fatalf("ok.txt is %q", data)
		}
	}
}

// TestOllamaToolsRefuseOtherNamesForGit: names that open .git without being
// called that (Windows trailing dots, 8.3 short names, links) are refused
// for reads, listings and writes, whether .git is a directory or, as in a
// git worktree, a file.
func TestOllamaToolsRefuseOtherNamesForGit(t *testing.T) {
	for _, kind := range []string{"dir", "file"} {
		t.Run(kind, func(t *testing.T) {
			cwd := t.TempDir()
			git := filepath.Join(cwd, ".git")
			if kind == "dir" {
				must(t, os.MkdirAll(git, 0o755))
				must(t, os.WriteFile(filepath.Join(git, "config"), []byte("[core]"), 0o644))
			} else {
				must(t, os.WriteFile(git, []byte("gitdir: /elsewhere/.git/worktrees/wt\n"), 0o644))
			}
			must(t, os.WriteFile(filepath.Join(cwd, "ok.txt"), []byte("fine"), 0o644))
			r := openRun(t, cwd)

			var names []string
			if runtime.GOOS == "windows" {
				names = append(names, ".git.", ".GIT.", ".git ", ".git./config", ".git./new.txt", ".git./hooks/pre-commit")
				if short, err := os.Lstat(filepath.Join(cwd, "GIT~1")); err == nil {
					if long, _ := os.Lstat(git); os.SameFile(short, long) {
						names = append(names, "GIT~1", "GIT~1/config", "GIT~1/new.txt")
					}
				} else {
					t.Log("8.3 names are disabled here; GIT~1 not tested")
				}
			}
			if os.Symlink(".git", filepath.Join(cwd, "link")) == nil {
				names = append(names, "link", "link/config", "link/new.txt")
			}
			if len(names) == 0 {
				t.Skip("no other names for .git on this system")
			}
			for _, p := range names {
				for _, c := range []struct {
					name string
					args map[string]string
				}{
					{"read_file", map[string]string{"path": p}},
					{"list_dir", map[string]string{"path": p}},
					{"write_file", map[string]string{"path": p, "content": "pwned"}},
				} {
					if got := call(t, r, c.name, c.args); !strings.HasPrefix(got, "error:") {
						t.Errorf("%s %q = %s", c.name, p, got)
					}
				}
			}
			if got := call(t, r, "list_dir", map[string]string{}); strings.Contains(got, ".git") || strings.Contains(got, "link") {
				t.Errorf("listing shows .git: %s", got)
			}
			if kind == "dir" {
				entries, _ := os.ReadDir(git)
				if len(entries) != 1 {
					t.Errorf("wrote inside .git: %v", entries)
				}
				if data, _ := os.ReadFile(filepath.Join(git, "config")); string(data) != "[core]" {
					t.Errorf(".git/config is %q", data)
				}
			} else if data, _ := os.ReadFile(git); !strings.HasPrefix(string(data), "gitdir:") {
				t.Errorf(".git is %q", data)
			}
			if got := call(t, r, "read_file", map[string]string{"path": "ok.txt"}); !strings.Contains(got, `"content":"fine"`) {
				t.Errorf("ordinary read: %s", got)
			}
		})
	}
}

// TestOllamaToolResultsFitAfterEscaping: content that JSON escaping makes
// longer is shown in part so the result stays valid JSON within the limit.
func TestOllamaToolResultsFitAfterEscaping(t *testing.T) {
	cwd := t.TempDir()
	must(t, os.WriteFile(filepath.Join(cwd, "esc.txt"), []byte(strings.Repeat("\t<>&\"\n", 10<<10/6)), 0o644))
	must(t, os.MkdirAll(filepath.Join(cwd, "many"), 0o755))
	for i := range 400 {
		must(t, os.WriteFile(filepath.Join(cwd, "many", fmt.Sprintf("%03d-%s.txt", i, strings.Repeat("n", 80))), nil, 0o644))
	}
	r := openRun(t, cwd)

	got := call(t, r, "read_file", map[string]string{"path": "esc.txt"})
	var read map[string]any
	if len(got) > maxToolResult || json.Unmarshal([]byte(got), &read) != nil {
		t.Fatalf("read: %d bytes, valid JSON %v", len(got), json.Valid([]byte(got)))
	}
	if _, ok := read["sha256"]; ok || read["content"] == "" || !strings.Contains(got, "only the start") {
		t.Fatalf("partial read: %.300s", got)
	}

	got = call(t, r, "list_dir", map[string]string{"path": "many"})
	var list struct {
		Entries []string `json:"entries"`
		Note    string   `json:"note"`
	}
	if len(got) > maxToolResult || json.Unmarshal([]byte(got), &list) != nil {
		t.Fatalf("list: %d bytes, valid JSON %v", len(got), json.Valid([]byte(got)))
	}
	if len(list.Entries) == 0 || len(list.Entries) >= 400 || !strings.Contains(list.Note, "400 entries") {
		t.Fatalf("list shows %d entries, note %q", len(list.Entries), list.Note)
	}
}

// TestOllamaToolsRefuseLinksOutOfTheWorktree: symbolic links and, on
// Windows, junctions that lead outside are refused by the OS, for reads,
// listings and writes.
func TestOllamaToolsRefuseLinksOutOfTheWorktree(t *testing.T) {
	parent := t.TempDir()
	outside := filepath.Join(parent, "outside")
	cwd := filepath.Join(parent, "wt")
	must(t, os.MkdirAll(outside, 0o755))
	must(t, os.MkdirAll(cwd, 0o755))
	must(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644))
	r := openRun(t, cwd)
	var links []string
	if os.Symlink(outside, filepath.Join(cwd, "link")) == nil {
		links = append(links, "link")
	}
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(cwd, "junc"), outside).CombinedOutput(); err == nil {
			links = append(links, "junc")
		} else {
			t.Logf("no junction: %v %s", err, out)
		}
	}
	if len(links) == 0 {
		t.Skip("cannot make symbolic links or junctions here")
	}
	for _, link := range links {
		for _, c := range []struct {
			name string
			args map[string]string
		}{
			{"read_file", map[string]string{"path": link + "/secret.txt"}},
			{"list_dir", map[string]string{"path": link}},
			{"write_file", map[string]string{"path": link + "/pwn.txt", "content": "x"}},
			{"write_file", map[string]string{"path": link + "/new/pwn.txt", "content": "x"}},
		} {
			if got := call(t, r, c.name, c.args); !strings.HasPrefix(got, "error:") || strings.Contains(got, `"content"`) {
				t.Errorf("%s %v = %s", c.name, c.args, got)
			}
		}
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 1 {
		t.Fatalf("wrote outside the worktree: %v", entries)
	}
}

// TestOllamaPartialReadsCannotBeReplaced: a file read_file showed only in
// part has no sha256, and write_file refuses to replace it.
func TestOllamaPartialReadsCannotBeReplaced(t *testing.T) {
	cwd := t.TempDir()
	big := strings.Repeat("x", 100<<10)
	must(t, os.WriteFile(filepath.Join(cwd, "big.txt"), []byte(big), 0o644))
	r := openRun(t, cwd)
	if got := call(t, r, "read_file", map[string]string{"path": "big.txt"}); strings.Contains(got, "sha256") {
		t.Fatalf("partial read has a sha256: %.200s", got)
	}
	got := call(t, r, "write_file", map[string]string{"path": "big.txt", "content": "short", "sha256": digest([]byte(big))})
	if !strings.Contains(got, "cannot replace") {
		t.Fatalf("write: %s", got)
	}
	if data, _ := os.ReadFile(filepath.Join(cwd, "big.txt")); string(data) != big {
		t.Fatal("big.txt was replaced")
	}
}

// TestOllamaStopSkipsTheRestOfTheReply: stopping while one tool call waits
// for approval runs none of the reply's other calls, and the history says
// the turn was stopped, not that the user declined.
func TestOllamaStopSkipsTheRestOfTheReply(t *testing.T) {
	f := newFakeOllama(t, func(w http.ResponseWriter, _ *http.Request, round int, _ ollama.ChatRequest) {
		if round > 0 {
			send(w, say("ok"), finished())
			return
		}
		send(w, map[string]any{"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
			map[string]any{"function": map[string]any{"name": "run_command", "arguments": map[string]any{"argv": []string{"go", "version"}}}},
			map[string]any{"function": map[string]any{"name": "write_file", "arguments": map[string]any{"path": "later.txt", "content": "x"}}},
		}}, "done": false}, finished())
	})
	e := setupOllama(t, f, llama)
	started, err := e.m.Start(e.task, e.cwd, "two things")
	must(t, err)
	var events []store.Event
	stopped := make(chan string, 1)
	must(t, e.m.Follow(context.Background(), e.task, started.After, func(ev store.Event) error {
		events = append(events, ev)
		if ev.Type == "approval" {
			go func() { state, _ := e.m.Stop(e.task); stopped <- state }()
		}
		return nil
	}))
	if state := <-stopped; state != "interrupted" {
		t.Fatalf("stop: %s %s", state, types(events))
	}
	e.m.Wait()
	if _, err := os.Stat(filepath.Join(e.cwd, "later.txt")); err == nil {
		t.Fatal("the second tool call ran after the stop")
	}
	if outcome(t, e.turn(t, "next", nil)) != "completed" {
		t.Fatal("next turn")
	}
	results := f.toolResults(t, 1)
	if len(results) != 1 || !strings.Contains(results[0], "stopped") || strings.Contains(results[0], "declined") {
		t.Fatalf("history: %q", results)
	}
}

func TestOllamaToolOutputsAreBounded(t *testing.T) {
	cwd := t.TempDir()
	must(t, os.WriteFile(filepath.Join(cwd, "big.txt"), []byte(strings.Repeat("x", 100<<10)), 0o644))
	r := openRun(t, cwd)
	got := call(t, r, "read_file", map[string]string{"path": "big.txt"})
	if len(got) > maxToolResult || !strings.Contains(got, "only the start") || !strings.Contains(got, `"bytes":102400`) {
		t.Fatalf("read %d bytes: %.200s", len(got), got)
	}
	// Commands do not run when the turn cannot ask.
	got = call(t, r, "run_command", map[string]any{"argv": []string{os.Args[0], fakeCommand, "0"}})
	if !strings.Contains(got, "cancelled") {
		t.Fatalf("command: %s", got)
	}
}

func TestOllamaHistoryIsBounded(t *testing.T) {
	defer func(n int) { ollamaHistoryMessages = n }(ollamaHistoryMessages)
	ollamaHistoryMessages = 5
	var msgs []ollama.Message
	for i := range 4 {
		msgs = append(msgs, ollama.Message{Role: "user", Content: fmt.Sprint("q", i)}, ollama.Message{Role: "assistant", Content: fmt.Sprint("a", i)})
	}
	got := boundHistory(msgs)
	if len(got) != 4 || got[0].Content != "q2" {
		t.Fatalf("kept %+v", got)
	}
	// The latest turn is kept even if it alone is over the limit.
	long := []ollama.Message{{Role: "user", Content: "q"}}
	for range 9 {
		long = append(long, ollama.Message{Role: "tool", Content: "r"})
	}
	if got := boundHistory(long); len(got) != 10 {
		t.Fatalf("kept %d", len(got))
	}
}

// TestOllamaRecordsTheTurnsUsage: the tokens Ollama reports for each request
// of a turn, tool rounds included, are recorded once as the turn ends.
func TestOllamaRecordsTheTurnsUsage(t *testing.T) {
	counted := func(prompt, reply int) any {
		return map[string]any{"message": map[string]any{"role": "assistant", "content": ""}, "done": true,
			"prompt_eval_count": prompt, "eval_count": reply}
	}
	f := newFakeOllama(t, func(w http.ResponseWriter, _ *http.Request, round int, _ ollama.ChatRequest) {
		if round == 0 {
			send(w, callTool("list_dir", map[string]string{"path": "."}), counted(100, 10))
			return
		}
		send(w, say("Done."), counted(150, 5))
	})
	e := setupOllama(t, f, llama)
	events := e.turn(t, "look", nil)
	if outcome(t, events) != "completed" || strings.Count(types(events), "usage") != 1 {
		t.Fatalf("events: %s", types(events))
	}
	usage, _ := find(events, "usage")
	var u Usage
	must(t, json.Unmarshal(usage.Data, &u))
	if u != (Usage{Auth: "local", InputTokens: 250, OutputTokens: 15}) {
		t.Fatalf("usage: %s", usage.Data)
	}
	if !strings.HasSuffix(types(events), "usage turn.completed") {
		t.Fatalf("usage is not recorded just before the turn ends: %s", types(events))
	}
}
