package agent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/claude"
	"github.com/NarForDev/narby/internal/claude/claudetest"
	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

// setupClaude is setup with Claude Code as the only provider; runs' arguments
// are logged to e.log.
func setupClaude(t *testing.T, opts claudetest.Options) *env {
	e := setup(t, codextest.Options{})
	opts.LogFile = filepath.Join(t.TempDir(), "claude.log")
	e.log = opts.LogFile
	e.m.cfg.Providers = []Provider{Claude(claudetest.Command(t, opts))}
	return e
}

func TestClaudeUsageIsLabelledWithTheKeyClaudeCodeReports(t *testing.T) {
	const key = "sk-ant-FAKE-TEST-KEY-not-real"
	t.Setenv("ANTHROPIC_API_KEY", key)
	e := setupClaude(t, claudetest.Options{})
	events := e.turn(t, "hello", nil)
	usage, ok := find(events, "usage")
	if !ok || field[string](t, usage, "auth") != "ANTHROPIC_API_KEY" {
		t.Fatalf("usage: %s in %s", usage.Data, types(events))
	}
	for _, ev := range events {
		if strings.Contains(string(ev.Data), key) {
			t.Fatalf("%s event holds the key", ev.Type)
		}
	}
	for _, run := range claudetest.ReadLog(t, e.log) {
		if strings.Contains(strings.Join(run, " "), key) {
			t.Fatal("the key was passed as an argument")
		}
	}
}

func TestClaudeStreamsThinking(t *testing.T) {
	e := setupClaude(t, claudetest.Options{})
	events := e.turn(t, "narrate", nil)
	thinking, ok := find(events, "reasoning.delta")
	if !ok || field[string](t, thinking, "text") != "Greet" || field[string](t, thinking, "item_id") != "m0" {
		t.Fatalf("events: %s", types(events))
	}
}

func TestClaudeUsageLimitWarningIsANotice(t *testing.T) {
	e := setupClaude(t, claudetest.Options{})
	events := e.turn(t, "limit", nil)
	if got := types(events); got != "turn.started notice delta delta message turn.completed" {
		t.Fatalf("events: %s", got)
	}
	notice, _ := find(events, "notice")
	if text := field[string](t, notice, "text"); !strings.HasPrefix(text, "Claude Code reports a usage limit warning: 90% used, resets ") {
		t.Fatalf("notice: %q", text)
	}
}

func TestClaudeTurnStreamsAndContinuesItsSession(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	e := setupClaude(t, claudetest.Options{})
	events := e.turn(t, "hello", nil)
	if got := types(events); got != "turn.started reasoning delta delta message usage turn.completed" || outcome(t, events) != "completed" {
		t.Fatalf("events: %s", got)
	}
	usage, _ := find(events, "usage")
	var u Usage
	must(t, json.Unmarshal(usage.Data, &u))
	if u.Auth != "none" || u.InputTokens != 1210 || u.CachedInputTokens != 1000 || u.OutputTokens != 50 ||
		u.SessionCostUSD == nil || *u.SessionCostUSD != 0.0125 {
		t.Fatalf("usage: %s", usage.Data)
	}
	if e.busy.Load() != 0 {
		t.Fatal("the turn is still tracked")
	}
	rec, err := e.store.Session(e.task, "codex", time.Now())
	if err != nil || rec.Provider != "claude" || !claudeSession.MatchString(rec.ThreadID) {
		t.Fatalf("session %+v %v", rec, err)
	}
	if outcome(t, e.turn(t, "again", nil)) != "completed" {
		t.Fatal("second turn")
	}
	runs := claudetest.ReadLog(t, e.log)
	if len(runs) != 2 {
		t.Fatalf("runs: %q", runs)
	}
	for _, want := range []string{"--strict-mcp-config", "--permission-prompt-tool", "mcp__narby__approve", "--setting-sources"} {
		if !slices.Contains(runs[0], want) {
			t.Errorf("first run lacks %s: %q", want, runs[0])
		}
	}
	if slices.Contains(runs[0], "--resume") || !slices.Contains(runs[1], rec.ThreadID) {
		t.Fatalf("resume: %q", runs)
	}
}

func TestClaudeApprovals(t *testing.T) {
	for _, c := range []struct {
		prompt, decision, outcome, want string
	}{
		{"run the tests", "accept", "completed", "Tests pass."},
		{"run the tests", "decline", "completed", "Skipped."},
		{"edit main", "accept", "completed", "Edited."},
		{"run the tests", "cancel", "interrupted", ""},
	} {
		t.Run(c.prompt+" "+c.decision, func(t *testing.T) {
			e := setupClaude(t, claudetest.Options{})
			events := e.turn(t, c.prompt, func(id int64) {
				if _, err := e.m.Decide(id, c.decision); err != nil {
					t.Error(err)
				}
			})
			if outcome(t, events) != c.outcome {
				t.Fatalf("events: %s", types(events))
			}
			approval, _ := find(events, "approval")
			if strings.HasPrefix(c.prompt, "run") {
				if field[string](t, approval, "kind") != "command" || field[string](t, approval, "detail") != "go test ./..." ||
					field[string](t, approval, "reason") != "run the tests" {
					t.Fatalf("approval: %s", approval.Data)
				}
			} else if field[string](t, approval, "kind") != "file_change" || field[string](t, approval, "detail") != "main.go" ||
				!strings.Contains(field[string](t, approval, "diff"), "-a\n+b") {
				t.Fatalf("approval: %s", approval.Data)
			}
			if c.want == "" {
				return
			}
			var said []string
			for _, ev := range events {
				if ev.Type == "message" {
					said = append(said, field[string](t, ev, "text"))
				}
			}
			if !slices.Contains(said, c.want) {
				t.Fatalf("messages %q, want %q", said, c.want)
			}
			result, ok := find(events, "command")
			if !ok {
				result, _ = find(events, "file_change")
			}
			want := map[string]string{"accept": "completed", "decline": "declined"}[c.decision]
			if field[string](t, result, "status") != want {
				t.Fatalf("result: %s", result.Data)
			}
		})
	}
}

func TestClaudeFailures(t *testing.T) {
	e := setupClaude(t, claudetest.Options{})
	events := e.turn(t, "fail please", nil)
	last := events[len(events)-1]
	if outcome(t, events) != "failed" || field[string](t, last, "error") != "model overloaded" {
		t.Fatalf("fail: %s", last.Data)
	}
	events = e.turn(t, "crash now", nil)
	last = events[len(events)-1]
	if outcome(t, events) != "failed" || !strings.Contains(field[string](t, last, "error"), "boom") {
		t.Fatalf("crash: %s", last.Data)
	}
	e = setupClaude(t, claudetest.Options{})
	e.m.cfg.Providers = []Provider{Claude([]string{"narby-no-such-claude"})}
	events = e.turn(t, "hello", nil)
	if outcome(t, events) != "failed" || !strings.Contains(field[string](t, events[len(events)-1], "error"), "not installed") {
		t.Fatalf("missing: %s", events[len(events)-1].Data)
	}
}

func TestClaudeStopKillsAndSteerIsRefused(t *testing.T) {
	e := setupClaude(t, claudetest.Options{})
	started, err := e.m.Start(e.task, e.cwd, "wait for me")
	must(t, err)
	var events []store.Event
	type stopped struct {
		steer error
		state string
	}
	done := make(chan stopped, 1)
	must(t, e.m.Follow(context.Background(), e.task, started.After, func(ev store.Event) error {
		events = append(events, ev)
		if ev.Type == "message" {
			go func() {
				steer := e.m.Steer(e.task, "also this")
				state, _ := e.m.Stop(e.task)
				done <- stopped{steer, state}
			}()
		}
		return nil
	}))
	r := <-done
	e.m.Wait()
	if !errors.Is(r.steer, ErrConflict) || !strings.Contains(r.steer.Error(), "queue") {
		t.Fatalf("steer: %v", r.steer)
	}
	last := events[len(events)-1]
	if r.state != "interrupted" || outcome(t, events) != "interrupted" || !strings.Contains(field[string](t, last, "error"), "killed") || e.busy.Load() != 0 {
		t.Fatalf("stop %q: %s %s", r.state, types(events), last.Data)
	}
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("the next turn did not run")
	}
}

func TestClaudeSessionIDsMustBeUUIDs(t *testing.T) {
	// A session id Claude Code reports that is not a UUID is not stored.
	e := setupClaude(t, claudetest.Options{SessionID: "--dangerously-skip-permissions"})
	events := e.turn(t, "hello", nil)
	if outcome(t, events) != "failed" || !strings.Contains(lastError(t, events), "not a UUID") {
		t.Fatalf("bad reported id: %s", types(events))
	}
	rec, _, err := e.store.TaskSession(e.task)
	must(t, err)
	if rec.ThreadID != "" {
		t.Fatalf("stored %q", rec.ThreadID)
	}
	// A stored id that is not a UUID is never passed to --resume.
	must(t, e.store.SetThread(rec.ID, "x --fork-session"))
	e.m.sessions = map[int64]*session{}
	events = e.turn(t, "hello", nil)
	if outcome(t, events) != "failed" || !strings.Contains(lastError(t, events), "not a session id") {
		t.Fatalf("bad stored id: %s", types(events))
	}
	if runs := claudetest.ReadLog(t, e.log); len(runs) != 1 {
		t.Fatalf("claude ran %d times", len(runs))
	}
}

func TestClaudeLostConversationStartsANewOne(t *testing.T) {
	e := setupClaude(t, claudetest.Options{ResumeFails: true})
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("first turn")
	}
	events := e.turn(t, "again", nil)
	if outcome(t, events) != "completed" {
		t.Fatalf("events: %s", types(events))
	}
	if notice, ok := find(events, "notice"); !ok || !strings.Contains(field[string](t, notice, "text"), "No conversation found") {
		t.Fatalf("notice: %s", types(events))
	}
	runs := claudetest.ReadLog(t, e.log)
	if len(runs) != 3 || !slices.Contains(runs[1], "--resume") || slices.Contains(runs[2], "--resume") {
		t.Fatalf("runs: %q", runs)
	}
}

// TestClaudeEarlyExitKeepsTheConversation: a resume that fails for another
// reason, such as a flag this claude rejects, must not lose the session.
func TestClaudeEarlyExitKeepsTheConversation(t *testing.T) {
	e := setupClaude(t, claudetest.Options{ResumeCrashes: true})
	if outcome(t, e.turn(t, "hello", nil)) != "completed" {
		t.Fatal("first turn")
	}
	before, err := e.store.Session(e.task, "codex", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	events := e.turn(t, "again", nil)
	if outcome(t, events) != "failed" {
		t.Fatalf("events: %s", types(events))
	}
	after, err := e.store.Session(e.task, "codex", time.Now())
	if err != nil || after.ThreadID == "" || after.ThreadID != before.ThreadID {
		t.Fatalf("session %+v, was %+v (%v)", after, before, err)
	}
	if runs := claudetest.ReadLog(t, e.log); len(runs) != 2 {
		t.Fatalf("runs: %q", runs)
	}
}

func TestApprovalsSayWhenInputIsCut(t *testing.T) {
	r := &claudeRun{cwd: "."}
	long := `{"query":"` + strings.Repeat("a", 600) + `"}`
	a := r.approvalFor(claude.Permission{ToolName: "mcp__x__search", Input: json.RawMessage(long)})
	if !strings.Contains(a.Detail, "cut: 612 bytes in all") {
		t.Fatalf("detail: %q", a.Detail)
	}
}

// TestClaudeStreamsOnlyTheMainAgentsThinking: thinking streams from the
// main agent alone, and deltas with no thinking text, such as the
// signature that ends a thinking block, show nothing.
func TestClaudeStreamsOnlyTheMainAgentsThinking(t *testing.T) {
	h := &recorder{}
	r := &claudeRun{h: h, tools: map[string]claude.Block{}, declined: map[string]bool{}, waiting: map[string]chan string{}}
	for _, line := range []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"tu1","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"sub"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":""}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"signature_delta","signature":"abc"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"main"}}}`,
	} {
		var m claude.Message
		must(t, json.Unmarshal([]byte(line), &m))
		r.onMessage(m)
	}
	if got := strings.Join(h.events, "\n"); got != `reasoning.delta {"item_id":"m1","text":"main"}` {
		t.Fatalf("events:\n%s", got)
	}
}
