package agent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NarForDev/suki/internal/codex/codextest"
)

// fakeProvider asks for one approval, then completes the turn with the
// decision it was given.
type fakeProvider struct {
	closed atomic.Int64
	began  atomic.Value // the Settings of the last turn begun
}

func (*fakeProvider) Name() string { return "fake" }

func (*fakeProvider) Models(context.Context) ([]Model, error) {
	return []Model{{ID: "small", Name: "Small", Default: true}}, nil
}

func (p *fakeProvider) Open(_ context.Context, _ string, h Handler) (Run, error) {
	return &fakeRun{p: p, h: h}, nil
}

type fakeRun struct {
	p *fakeProvider
	h Handler
}

func (r *fakeRun) Begin(_ context.Context, thread, prompt string, settings Settings) (string, error) {
	r.p.began.Store(settings)
	r.h.Thread("thread-1")
	r.h.Event("message", map[string]string{"item_id": "m1", "text": "Hello"})
	if !r.h.Approval("req-1", ApprovalRequest{Kind: "command", Detail: "make"}) {
		r.h.Done("failed", "approval refused")
	}
	return "turn-1", nil
}

func (r *fakeRun) Answer(key, decision string) error {
	if key != "req-1" {
		return errors.New("wrong key " + key)
	}
	go func() { // as an agent would: after the reply, not within it
		r.h.Event("message", map[string]string{"text": decision})
		r.h.Done("completed", "")
	}()
	return nil
}

func (*fakeRun) Steer(context.Context, string) error { return nil }
func (*fakeRun) Interrupt(context.Context) error     { return nil }
func (r *fakeRun) Close()                            { r.p.closed.Add(1) }

func TestManagerRunsAnyProvider(t *testing.T) {
	e := setup(t, codextest.Options{})
	p := &fakeProvider{}
	e.m.cfg.Providers = []Provider{p}
	events := e.turn(t, "hi", func(id int64) {
		if _, err := e.m.Decide(id, "accept"); err != nil {
			t.Error(err)
		}
	})
	if got := types(events); got != "turn.started message approval approval.decided message turn.completed" {
		t.Fatalf("events: %s", got)
	}
	if outcome(t, events) != "completed" || field[string](t, events[4], "text") != "accept" || p.closed.Load() != 1 {
		t.Fatalf("outcome %s, answer %s, closed %d", outcome(t, events), events[4].Data, p.closed.Load())
	}
	rec, err := e.store.Session(e.task, "other", time.Now())
	if err != nil || rec.Provider != "fake" || rec.ThreadID != "thread-1" {
		t.Fatalf("session %+v %v", rec, err)
	}
}

// TestNoTurnStartsAfterClose covers a request that reaches Start while the
// supervisor shuts down: its agent process would outlive the shutdown.
func TestNoTurnStartsAfterClose(t *testing.T) {
	e := setup(t, codextest.Options{})
	p := &fakeProvider{}
	e.m.cfg.Providers = []Provider{p}
	e.m.Close()
	if _, err := e.m.Start(e.task, e.cwd, "too late"); !errors.Is(err, ErrConflict) {
		t.Fatalf("started after Close: %v", err)
	}
	if p.closed.Load() != 0 {
		t.Fatal("an agent was opened")
	}
}

// TestSettingsReachTheProvider: a task's settings are stored and passed to
// the provider when its next turn begins.
func TestSettingsReachTheProvider(t *testing.T) {
	e := setup(t, codextest.Options{})
	p := &fakeProvider{}
	e.m.cfg.Providers = []Provider{p}
	want := Settings{Model: "small", Effort: "high", Personality: "terse"}
	if err := e.m.SetSettings(e.task, want); err != nil {
		t.Fatal(err)
	}
	if got, _, err := e.m.Settings(e.task); err != nil || got != Provider(p) {
		t.Fatalf("provider %v %v", got, err)
	}
	e.turn(t, "hi", func(id int64) { e.m.Decide(id, "accept") })
	if got := p.began.Load(); got != want {
		t.Fatalf("began with %+v", got)
	}
	rec, err := e.store.Session(e.task, "other", time.Now())
	if err != nil || rec.Settings != want {
		t.Fatalf("stored %+v %v", rec, err)
	}
}

// TestCodexRefusesSettingsItCannotApply: until Codex applies settings, a
// turn with any fails instead of silently running with the defaults.
func TestCodexRefusesSettingsItCannotApply(t *testing.T) {
	e := setup(t, codextest.Options{})
	if err := e.m.SetSettings(e.task, Settings{Model: "gpt-x"}); err != nil {
		t.Fatal(err)
	}
	events := e.turn(t, "hi", nil)
	if outcome(t, events) != "failed" {
		t.Fatalf("events: %s", types(events))
	}
}
