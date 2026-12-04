package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/claude/claudetest"
	"github.com/NarForDev/narby/internal/codex"
	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/ollama"
	"github.com/NarForDev/narby/internal/store"
)

func TestMain(m *testing.M) {
	codextest.Main()
	claudetest.Main()
	fakeCommandMain()
	os.Exit(m.Run())
}

type env struct {
	m      *Manager
	store  *store.Store
	task   int64
	cwd    string
	log    string
	busy   atomic.Int64
	cancel context.CancelFunc
}

func setup(t *testing.T, opts codextest.Options) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "narby.db"))
	must(t, err)
	e := &env{store: st, cwd: t.TempDir(), log: filepath.Join(t.TempDir(), "codex.log")}
	p, err := st.AddProject("repo", e.cwd, time.Now())
	must(t, err)
	e.task, err = st.CreateTask(p.ID, "Fix", "fix", store.Goal{}, time.Now())
	must(t, err)
	opts.LogFile = e.log
	ops, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.m = New(Config{Store: st, Providers: []Provider{Codex(codextest.Command(t, opts), "test")}, Ops: ops,
		Track: func() func() { e.busy.Add(1); return func() { e.busy.Add(-1) } }})
	t.Cleanup(func() { cancel(); e.m.Wait(); st.Close() })
	return e
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// turn starts prompt and returns its events once it ends; onApproval, if
// set, is called with each approval id as it arrives.
func (e *env) turn(t *testing.T, prompt string, onApproval func(id int64)) []store.Event {
	t.Helper()
	started, err := e.m.Start(e.task, e.cwd, prompt)
	must(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var events []store.Event
	err = e.m.Follow(ctx, e.task, started.After, func(ev store.Event) error {
		events = append(events, ev)
		if ev.Type == "approval" && onApproval != nil {
			onApproval(field[int64](t, ev, "approval_id"))
		}
		return nil
	})
	must(t, err)
	e.m.Wait()
	return events
}

func field[T any](t *testing.T, ev store.Event, name string) T {
	t.Helper()
	var data map[string]json.RawMessage
	must(t, json.Unmarshal(ev.Data, &data))
	var v T
	if raw, ok := data[name]; ok {
		must(t, json.Unmarshal(raw, &v))
	}
	return v
}

func find(events []store.Event, typ string) (store.Event, bool) {
	for _, ev := range events {
		if ev.Type == typ {
			return ev, true
		}
	}
	return store.Event{}, false
}

func types(events []store.Event) string {
	var out []string
	for _, ev := range events {
		out = append(out, ev.Type)
	}
	return strings.Join(out, " ")
}

func outcome(t *testing.T, events []store.Event) string {
	t.Helper()
	last := events[len(events)-1]
	if last.Type != "turn.completed" {
		t.Fatalf("last event %q in %s", last.Type, types(events))
	}
	return field[string](t, last, "state")
}

func TestTurnStreamsReasoningAndCommandOutput(t *testing.T) {
	e := setup(t, codextest.Options{})
	events := e.turn(t, "narrate", nil)
	var reasoning, output string
	for _, ev := range events {
		switch ev.Type {
		case "reasoning.delta":
			reasoning += field[string](t, ev, "text")
		case "output.delta":
			output += field[string](t, ev, "text")
		}
	}
	if reasoning != "Look\nTest" || output != "go1\n" {
		t.Fatalf("reasoning %q, output %q in %s", reasoning, output, types(events))
	}
	session, _, err := e.store.TaskSession(e.task)
	must(t, err)
	stored, err := e.store.Events(session.ID, 0)
	must(t, err)
	for _, ev := range stored {
		if strings.HasSuffix(ev.Type, "delta") {
			t.Fatalf("stored %s", types(stored))
		}
	}
}

// TestReasoningSummaryPartsStartLines: a summary's first part starts no
// line, so streamed reasoning matches the stored parts joined by newlines.
func TestReasoningSummaryPartsStartLines(t *testing.T) {
	h := &recorder{}
	r := &codexRun{h: h}
	for _, n := range []struct{ method, params string }{
		{"item/reasoning/summaryPartAdded", `{"itemId":"r1","summaryIndex":0}`},
		{"item/reasoning/summaryTextDelta", `{"itemId":"r1","delta":"Look"}`},
		{"item/reasoning/summaryPartAdded", `{"itemId":"r1","summaryIndex":1}`},
		{"item/reasoning/summaryTextDelta", `{"itemId":"r1","delta":"Test"}`},
	} {
		r.notify(codex.Notification{Method: n.method, Params: json.RawMessage(n.params)})
	}
	want := []string{
		`reasoning.delta {"item_id":"r1","text":"Look"}`,
		`reasoning.delta {"item_id":"r1","text":"\n"}`,
		`reasoning.delta {"item_id":"r1","text":"Test"}`,
	}
	if !slices.Equal(h.events, want) {
		t.Fatalf("events:\n%s", strings.Join(h.events, "\n"))
	}
}

func TestTurnStreamsStoresAndResumesItsThread(t *testing.T) {
	e := setup(t, codextest.Options{})
	events := e.turn(t, "hello", nil)
	if got := types(events); got != "turn.started reasoning delta delta message item usage turn.completed" {
		t.Fatalf("events: %s", got)
	}
	if msg, _ := find(events, "message"); field[string](t, msg, "text") != "Hello from fake codex." {
		t.Fatalf("message: %s", msg.Data)
	}
	// The turn's own tokens, not the thread's total; Codex did not report
	// an account because the fake is signed out.
	usage, _ := find(events, "usage")
	var u Usage
	must(t, json.Unmarshal(usage.Data, &u))
	if u != (Usage{InputTokens: 150, CachedInputTokens: 30, OutputTokens: 15}) {
		t.Fatalf("usage: %s", usage.Data)
	}
	if outcome(t, events) != "completed" || e.busy.Load() != 0 {
		t.Fatalf("outcome %s, busy %d", outcome(t, events), e.busy.Load())
	}
	session, _, err := e.store.TaskSession(e.task)
	must(t, err)
	stored, err := e.store.Events(session.ID, 0)
	must(t, err)
	if len(stored) != len(events)-2 {
		t.Fatalf("stored %s; want all but the deltas", types(stored))
	}

	e.turn(t, "again", nil)
	var threads []string
	for _, req := range codextest.ReadLog(t, e.log) {
		switch req.Method {
		case "thread/start", "thread/resume":
			var p struct {
				ThreadID string `json:"threadId"`
			}
			must(t, json.Unmarshal(req.Params, &p))
			threads = append(threads, req.Method+" "+p.ThreadID)
		case "turn/start":
			var p struct {
				Cwd            string `json:"cwd"`
				ApprovalPolicy string `json:"approvalPolicy"`
				SandboxPolicy  struct {
					Type          string `json:"type"`
					NetworkAccess bool   `json:"networkAccess"`
				} `json:"sandboxPolicy"`
			}
			must(t, json.Unmarshal(req.Params, &p))
			if p.Cwd != e.cwd || p.ApprovalPolicy != "on-request" || p.SandboxPolicy.Type != "workspaceWrite" || p.SandboxPolicy.NetworkAccess {
				t.Fatalf("turn policy: %+v", p)
			}
		}
	}
	if len(threads) != 2 || threads[0] != "thread/start " || !strings.HasPrefix(threads[1], "thread/resume thread-") {
		t.Fatalf("threads: %q", threads)
	}
}

func TestCodexUsageIsLabelledWithTheAccount(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	must(t, os.WriteFile(state, []byte("signed-in"), 0o600))
	e := setup(t, codextest.Options{StateFile: state})
	usage, ok := find(e.turn(t, "hello", nil), "usage")
	if !ok || field[string](t, usage, "auth") != "chatgpt" || field[string](t, usage, "plan") != "plus" {
		t.Fatalf("usage: %s", usage.Data)
	}
	// A turn with no token report records no usage.
	if _, ok := find(e.turn(t, "edit main.go", func(id int64) { e.m.Decide(id, "decline") }), "usage"); ok {
		t.Fatal("usage without a token report")
	}
}

func TestCommandApprovalDecisions(t *testing.T) {
	for decision, want := range map[string]string{"accept": "completed", "decline": "declined", "cancel": ""} {
		t.Run(decision, func(t *testing.T) {
			e := setup(t, codextest.Options{})
			var approval int64
			events := e.turn(t, "run the tests", func(id int64) {
				approval = id
				if _, err := e.m.Decide(id, decision); err != nil {
					t.Error(err)
				}
			})
			ask, _ := find(events, "approval")
			if field[string](t, ask, "detail") != "go test ./..." || field[string](t, ask, "cwd") != e.cwd || field[string](t, ask, "reason") != "run the tests" {
				t.Fatalf("approval: %s", ask.Data)
			}
			if a, _ := e.store.Approval(approval); a.State != decisions[decision] {
				t.Fatalf("stored approval: %+v", a)
			}
			if _, err := e.m.Decide(approval, "accept"); !errors.Is(err, ErrConflict) {
				t.Fatalf("decided twice: %v", err)
			}
			command, ran := find(events, "command")
			switch {
			case want == "":
				if ran || outcome(t, events) != "interrupted" {
					t.Fatalf("cancel: %s", types(events))
				}
			case field[string](t, command, "status") != want:
				t.Fatalf("command: %s", command.Data)
			case want == "completed" && (field[int](t, command, "exit_code") != 0 || !strings.Contains(field[string](t, command, "output"), "ok")):
				t.Fatalf("command: %s", command.Data)
			}
		})
	}
}

func TestFileChangeApprovalShowsFilesAndDiff(t *testing.T) {
	e := setup(t, codextest.Options{})
	events := e.turn(t, "edit main", func(id int64) { _, _ = e.m.Decide(id, "decline") })
	ask, _ := find(events, "approval")
	if field[string](t, ask, "kind") != "file_change" || field[string](t, ask, "detail") != "main.go" || !strings.Contains(field[string](t, ask, "diff"), "+new") {
		t.Fatalf("approval: %s", ask.Data)
	}
	if change, _ := find(events, "file_change"); field[string](t, change, "status") != "declined" {
		t.Fatalf("file change: %s", change.Data)
	}
}

func TestWithdrawnApprovalExpires(t *testing.T) {
	e := setup(t, codextest.Options{})
	var approval int64
	events := e.turn(t, "resolve it", func(id int64) { approval = id })
	if decided, _ := find(events, "approval.decided"); field[string](t, decided, "state") != "expired" {
		t.Fatalf("events: %s", types(events))
	}
	if _, err := e.m.Decide(approval, "accept"); !errors.Is(err, ErrConflict) {
		t.Fatalf("decided a withdrawn approval: %v", err)
	}
}

func TestCrashFailsTheTurnOnly(t *testing.T) {
	e := setup(t, codextest.Options{})
	events := e.turn(t, "crash now", nil)
	last := events[len(events)-1]
	if outcome(t, events) != "failed" || !strings.Contains(field[string](t, last, "error"), "codex stopped") || e.busy.Load() != 0 {
		t.Fatalf("crash: %s %s", types(events), last.Data)
	}
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("the next turn did not run")
	}
}

func TestShutdownEndsTurnAndExpiresApprovals(t *testing.T) {
	e := setup(t, codextest.Options{})
	events := e.turn(t, "run the tests", func(int64) { e.cancel() })
	if outcome(t, events) != "lost" {
		t.Fatalf("events: %s", types(events))
	}
	if decided, _ := find(events, "approval.decided"); field[string](t, decided, "state") != "expired" {
		t.Fatalf("approval: %s", decided.Data)
	}
	if pending, _ := e.store.PendingApprovals(); len(pending) != 0 {
		t.Fatalf("pending: %+v", pending)
	}
}

func TestOneTurnAtATimeAndHold(t *testing.T) {
	e := setup(t, codextest.Options{})
	asked := make(chan int64, 1)
	started, err := e.m.Start(e.task, e.cwd, "run the tests")
	must(t, err)
	go func() {
		_ = e.m.Follow(context.Background(), e.task, started.After, func(ev store.Event) error {
			if ev.Type == "approval" {
				asked <- field[int64](t, ev, "approval_id")
			}
			return nil
		})
	}()
	id := <-asked
	if _, err := e.m.Start(e.task, e.cwd, "second"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second turn: %v", err)
	}
	if err := e.m.Hold(e.task); !errors.Is(err, ErrConflict) {
		t.Fatalf("held a running task: %v", err)
	}
	_, err = e.m.Decide(id, "accept")
	must(t, err)
	e.m.Wait()

	must(t, e.m.Hold(e.task))
	if _, err := e.m.Start(e.task, e.cwd, "while held"); !errors.Is(err, ErrConflict) {
		t.Fatalf("started while held: %v", err)
	}
	e.m.Release(e.task)
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("turn after release")
	}
}

func TestFailedTurnReportsTheError(t *testing.T) {
	e := setup(t, codextest.Options{})
	events := e.turn(t, "fail please", nil)
	if ev, _ := find(events, "error"); field[string](t, ev, "message") != "model unavailable" || outcome(t, events) != "failed" {
		t.Fatalf("events: %s", types(events))
	}
}

func TestLostConversationStartsANewOne(t *testing.T) {
	e := setup(t, codextest.Options{ResumeFails: true})
	e.turn(t, "hello", nil)
	events := e.turn(t, "again", nil)
	if notice, ok := find(events, "notice"); !ok || !strings.Contains(field[string](t, notice, "text"), "starting a new one") {
		t.Fatalf("events: %s", types(events))
	}
	if outcome(t, events) != "completed" {
		t.Fatal("turn after a lost conversation")
	}
}

func TestUnreadySandboxFallsBackToReadOnly(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the sandbox readiness check is Windows-only")
	}
	e := setup(t, codextest.Options{Sandbox: "notConfigured"})
	if _, ok := find(e.turn(t, "hello", nil), "notice"); !ok {
		t.Fatal("no notice")
	}
	for _, req := range codextest.ReadLog(t, e.log) {
		if req.Method == "turn/start" && (!strings.Contains(string(req.Params), `"readOnly"`) || !strings.Contains(string(req.Params), `"untrusted"`)) {
			t.Fatalf("turn/start: %s", req.Params)
		}
	}
}

func TestLaggingFollowerIsDropped(t *testing.T) {
	defer func(n int) { subscriberBuffer = n }(subscriberBuffer)
	subscriberBuffer = 1
	e := setup(t, codextest.Options{})
	started, err := e.m.Start(e.task, e.cwd, "hello")
	must(t, err)
	release := make(chan struct{})
	go func() { e.m.Wait(); close(release) }() // the turn ends while the follower is stuck
	err = e.m.Follow(context.Background(), e.task, started.After, func(store.Event) error {
		<-release
		return nil
	})
	if !errors.Is(err, ErrLagged) {
		t.Fatalf("got %v", err)
	}
}

// TestDeltasDoNotDropAFollower: a follower behind by most of its buffer
// misses deltas, which are not stored, rather than every later event.
func TestDeltasDoNotDropAFollower(t *testing.T) {
	defer func(n int) { subscriberBuffer = n }(subscriberBuffer)
	subscriberBuffer = 8
	f := newFakeOllama(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ ollama.ChatRequest) {
		for range 50 {
			send(w, say("x"))
		}
		send(w, finished())
	})
	e := setupOllama(t, f, llama)
	started, err := e.m.Start(e.task, e.cwd, "hello")
	must(t, err)
	release := make(chan struct{})
	go func() { e.m.Wait(); close(release) }() // the turn ends while the follower is stuck
	var events []store.Event
	err = e.m.Follow(context.Background(), e.task, started.After, func(ev store.Event) error {
		<-release
		events = append(events, ev)
		return nil
	})
	must(t, err)
	deltas := strings.Count(types(events), "delta")
	if !strings.HasSuffix(types(events), "message turn.completed") || deltas == 0 || deltas >= 50 {
		t.Fatalf("events: %s", types(events))
	}
	if msg, _ := find(events, "message"); field[string](t, msg, "text") != strings.Repeat("x", 50) {
		t.Fatalf("message: %s", msg.Data)
	}
}

func TestMissingCodexFailsTheTurn(t *testing.T) {
	e := setup(t, codextest.Options{})
	e.m.cfg.Providers = []Provider{Codex([]string{"narby-no-such-codex"}, "test")}
	events := e.turn(t, "hello", nil)
	if outcome(t, events) != "failed" || !strings.Contains(field[string](t, events[len(events)-1], "error"), "not installed") {
		t.Fatalf("events: %s %s", types(events), events[len(events)-1].Data)
	}
}

// stopOn starts prompt, stops the turn when its first message arrives, and
// returns the turn's events once it has ended.
func (e *env) stopOn(t *testing.T, prompt string) []store.Event {
	t.Helper()
	started, err := e.m.Start(e.task, e.cwd, prompt)
	must(t, err)
	var events []store.Event
	stopped := make(chan string, 1)
	must(t, e.m.Follow(context.Background(), e.task, started.After, func(ev store.Event) error {
		events = append(events, ev)
		if ev.Type == "message" {
			go func() {
				state, err := e.m.Stop(e.task)
				if err != nil {
					t.Error(err)
				}
				stopped <- state
			}()
		}
		return nil
	}))
	if state := <-stopped; state != "interrupted" {
		t.Errorf("stop reported %q", state)
	}
	e.m.Wait()
	return events
}

func TestStopInterruptsTheTurn(t *testing.T) {
	e := setup(t, codextest.Options{})
	if _, err := e.m.Stop(e.task); !errors.Is(err, ErrConflict) {
		t.Fatalf("stop with no turn: %v", err)
	}
	events := e.stopOn(t, "wait for me")
	last := events[len(events)-1]
	if outcome(t, events) != "interrupted" || field[string](t, last, "error") != "" || e.busy.Load() != 0 {
		t.Fatalf("stop: %s %s", types(events), last.Data)
	}
	var params string
	for _, l := range codextest.ReadLog(t, e.log) {
		if l.Method == "turn/interrupt" {
			params = string(l.Params)
		}
	}
	if !strings.Contains(params, `"threadId":"thread-`) || !strings.Contains(params, `"turnId":"turn-`) {
		t.Fatalf("interrupt params: %q", params)
	}
	if _, err := e.m.Stop(e.task); !errors.Is(err, ErrConflict) {
		t.Fatalf("stop after the turn ended: %v", err)
	}
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("the next turn did not run")
	}
}

func TestStopKillsATurnThatDoesNotEnd(t *testing.T) {
	defer func(d time.Duration) { StopTimeout = d }(StopTimeout)
	StopTimeout = 200 * time.Millisecond
	e := setup(t, codextest.Options{})
	events := e.stopOn(t, "stall")
	last := events[len(events)-1]
	if outcome(t, events) != "interrupted" || !strings.Contains(field[string](t, last, "error"), "killed") || e.busy.Load() != 0 {
		t.Fatalf("stop: %s %s", types(events), last.Data)
	}
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("the next turn did not run")
	}
}
