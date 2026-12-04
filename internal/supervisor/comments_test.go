package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/git"
)

// scriptedProvider runs every turn at once: it says Message and completes.
// A read-only turn first asks to run a command, and writes Touch into its
// worktree if set, as a process outside Narby could.
type scriptedProvider struct {
	mu      sync.Mutex
	opened  []openedTurn
	Message string
	Touch   string
	Hold    chan struct{} // if set, a review waits for it to close before finishing
}

type openedTurn struct {
	ReadOnly bool
	Cwd      string
	Thread   string
	Prompt   string
}

func (*scriptedProvider) Name() string { return "scripted" }

func (*scriptedProvider) Models(context.Context) ([]agent.Model, error) {
	return nil, errors.ErrUnsupported
}

func (p *scriptedProvider) Open(_ context.Context, cwd string, h agent.Handler) (agent.Run, error) {
	return &scriptedRun{p: p, cwd: cwd, h: h}, nil
}

func (p *scriptedProvider) OpenReadOnly(_ context.Context, cwd string, h agent.Handler) (agent.Run, error) {
	return &scriptedRun{p: p, cwd: cwd, h: h, readOnly: true}, nil
}

// turns returns the turns begun so far.
func (p *scriptedProvider) turns() []openedTurn {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]openedTurn(nil), p.opened...)
}

type scriptedRun struct {
	p        *scriptedProvider
	cwd      string
	h        agent.Handler
	readOnly bool
}

func (r *scriptedRun) Begin(_ context.Context, thread, prompt string, _ agent.Settings) (string, error) {
	r.p.mu.Lock()
	r.p.opened = append(r.p.opened, openedTurn{ReadOnly: r.readOnly, Cwd: r.cwd, Thread: thread, Prompt: prompt})
	message, touch := r.p.Message, r.p.Touch
	r.p.mu.Unlock()
	go func() {
		if r.readOnly {
			if r.h.Approval("1", agent.ApprovalRequest{Kind: "command", Detail: "rm -rf ."}) {
				panic("a review's approval was not refused")
			}
			if touch != "" {
				os.WriteFile(filepath.Join(r.cwd, touch), []byte("touched\n"), 0o600)
			}
			if r.p.Hold != nil {
				<-r.p.Hold
			}
		}
		r.h.Event("message", map[string]string{"text": message})
		r.h.Done("completed", "")
	}()
	return "turn-1", nil
}

func (*scriptedRun) Steer(context.Context, string) error { return errors.New("no steering") }
func (*scriptedRun) Interrupt(context.Context) error     { return nil }
func (*scriptedRun) Answer(string, string) error         { return errors.New("no approvals") }
func (*scriptedRun) Close()                              {}

// serveScripted serves dir with p as the only provider and returns a task
// started on a repository whose a.txt has three lines.
func serveScripted(t *testing.T, dir string, p *scriptedProvider) TaskView {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Config{Dir: dir, Version: "test", Providers: []agent.Provider{p}}) }()
	t.Cleanup(func() { cancel(); <-done })
	status(t, dir, func() error { return nil })
	repo := newRepo(t, "")
	must(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\ntwo\nthree\n"), 0o600))
	for _, args := range [][]string{{"add", "a.txt"}, {"commit", "-q", "-m", "a"}} {
		if _, err := git.Run(context.Background(), repo, git.DefaultTimeout, args...); err != nil {
			t.Fatal(err)
		}
	}
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	return task
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
}

func TestCommentsCarryTheirRevisionAndGoStale(t *testing.T) {
	dir := stateDir(t)
	p := &scriptedProvider{Message: "Done."}
	task := serveScripted(t, dir, p)
	wt := task.Workspace.Path
	writeFile(t, wt, "a.txt", "one\nTWO\nthree\n")
	head, err := git.ResolveCommit(context.Background(), wt, "HEAD")
	must(t, err)

	var onWorktree, onBase CommentView
	must(t, call(t, dir, "comment.add", commentAddParams{Task: task.ID, Path: `.\a.txt`, Start: 2, Body: "Why shout?"}, &onWorktree))
	if !onWorktree.Worktree || onWorktree.Commit != head || onWorktree.Lines != "TWO" || onWorktree.Path != "a.txt" || onWorktree.Outdated || onWorktree.Blob == "" {
		t.Fatalf("worktree comment: %+v", onWorktree)
	}
	must(t, call(t, dir, "comment.add", commentAddParams{Task: task.ID, Path: "a.txt", Start: 1, End: 2, Rev: "base", Body: "Keep these"}, &onBase))
	if onBase.Worktree || onBase.Commit != task.Workspace.BaseCommit || onBase.Lines != "one\ntwo" || !onBase.Outdated {
		t.Fatalf("base comment: %+v", onBase)
	}

	for _, tc := range []struct {
		p    commentAddParams
		code string
	}{
		{commentAddParams{Task: task.ID, Path: "a.txt", Start: 4, Body: "x"}, "bad_request"},
		{commentAddParams{Task: task.ID, Path: "a.txt", Start: 0, Body: "x"}, "bad_request"},
		{commentAddParams{Task: task.ID, Path: "a.txt", Start: 1, Body: "  "}, "bad_request"},
		{commentAddParams{Task: task.ID, Path: "../a.txt", Start: 1, Body: "x"}, "bad_request"},
		{commentAddParams{Task: task.ID, Path: ".git/config", Start: 1, Body: "x"}, "bad_request"},
		{commentAddParams{Task: task.ID, Path: "missing.txt", Start: 1, Body: "x"}, "not_found"},
		{commentAddParams{Task: task.ID, Path: "a.txt", Start: 1, Rev: "nope", Body: "x"}, "not_found"},
		{commentAddParams{Task: 99, Path: "a.txt", Start: 1, Body: "x"}, "not_found"},
	} {
		if err := call(t, dir, "comment.add", tc.p, nil); errCode(err) != tc.code {
			t.Errorf("add %+v: %v, want %s", tc.p, err, tc.code)
		}
	}

	// Editing the commented line makes the comment outdated.
	writeFile(t, wt, "a.txt", "one\nTwo\nthree\n")
	var list []CommentView
	must(t, call(t, dir, "comment.list", commentListParams{Task: task.ID}, &list))
	if len(list) != 2 || !list[0].Outdated || list[0].Current != "Two" || list[0].SentAt != nil {
		t.Fatalf("list: %+v", list)
	}

	var sent CommentsSent
	must(t, call(t, dir, "comment.send", commentSendParams{Task: task.ID}, &sent))
	if len(sent.Sent) != 2 || sent.TurnID == 0 || sent.Queued != nil {
		t.Fatalf("sent: %+v", sent)
	}
	turns := waitForTurns(t, p, 1)
	prompt := turns[0].Prompt
	for _, want := range []string{
		"a.txt, line 2, as of the working tree on top of commit " + head,
		"    | TWO\nWhy shout?",
		"Outdated: the lines have changed in the worktree",
		"a.txt, lines 1-2, as of commit " + task.Workspace.BaseCommit,
		"    | one\n    | two\nKeep these",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if turns[0].ReadOnly {
		t.Fatal("comments were sent in a read-only turn")
	}
	must(t, call(t, dir, "comment.list", commentListParams{Task: task.ID, Pending: true}, &list))
	if len(list) != 0 {
		t.Fatalf("pending after send: %+v", list)
	}
	if err := call(t, dir, "comment.send", commentSendParams{Task: task.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("send with nothing pending: %v", err)
	}
	if err := call(t, dir, "comment.send", commentSendParams{Task: task.ID, IDs: []int64{onBase.ID}}, nil); errCode(err) != "not_found" {
		t.Fatalf("resend a sent comment: %v", err)
	}
	must(t, call(t, dir, "comment.remove", idParams{ID: onBase.ID}, nil))
	if err := call(t, dir, "comment.remove", idParams{ID: onBase.ID}, nil); errCode(err) != "not_found" {
		t.Fatalf("remove twice: %v", err)
	}
}

func waitForTurns(t *testing.T, p *scriptedProvider, n int) []openedTurn {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if turns := p.turns(); len(turns) >= n {
			return turns
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d turns began", len(p.turns()))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// reviewEvents runs an agent review of the task over IPC, calling during
// for each event while it runs.
func reviewEvents(t *testing.T, dir string, task int64, during func(AgentReviewEvent)) ([]AgentReviewEvent, error) {
	t.Helper()
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	var events []AgentReviewEvent
	err = client.Stream(context.Background(), "review.agent", taskParams{Task: task}, func(raw json.RawMessage) error {
		var e AgentReviewEvent
		must(t, json.Unmarshal(raw, &e))
		events = append(events, e)
		if during != nil {
			during(e)
		}
		return nil
	})
	return events, err
}

func TestAgentReviewOfAFixedSnapshotGoesStale(t *testing.T) {
	dir := stateDir(t)
	p := &scriptedProvider{Message: "a.txt:2 low: shouting", Hold: make(chan struct{})}
	task := serveScripted(t, dir, p)
	wt := task.Workspace.Path
	if _, err := reviewEvents(t, dir, task.ID, nil); errCode(err) != "conflict" {
		t.Fatalf("review without changes: %v", err)
	}
	writeFile(t, wt, "a.txt", "one\nTWO\nthree\n")

	held := false
	events, err := reviewEvents(t, dir, task.ID, func(e AgentReviewEvent) {
		if e.Type == "progress" && !held {
			held = true
			if err := call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "hi"}, nil); errCode(err) != "conflict" {
				t.Errorf("turn during a review: %v", err)
			}
			close(p.Hold)
		}
	})
	must(t, err)
	if len(events) < 3 || events[0].Snapshot == nil || events[len(events)-1].Review == nil {
		t.Fatalf("events: %+v", events)
	}
	snap, review := events[0].Snapshot, events[len(events)-1].Review
	head, err := git.ResolveCommit(context.Background(), wt, "HEAD")
	must(t, err)
	if snap.Base != task.Workspace.BaseCommit || snap.Head != head || snap.Fingerprint == "" {
		t.Fatalf("snapshot: %+v", snap)
	}
	if !strings.Contains(events[1].Text, "refused command: rm -rf .") {
		t.Fatalf("progress: %+v", events[1])
	}
	if review.State != "completed" || review.Findings != "a.txt:2 low: shouting" || review.Stale || review.Fingerprint != snap.Fingerprint || review.Provider != "scripted" {
		t.Fatalf("review: %+v", review)
	}
	turns := p.turns()
	if len(turns) != 1 || !turns[0].ReadOnly || turns[0].Thread != "" || turns[0].Cwd != wt {
		t.Fatalf("turns: %+v", turns)
	}
	for _, want := range []string{"+TWO", "-two", "base commit " + task.Workspace.BaseCommit, "read-only review"} {
		if !strings.Contains(turns[0].Prompt, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, turns[0].Prompt)
		}
	}

	var list []AgentReviewView
	must(t, call(t, dir, "review.agent.list", taskParams{Task: task.ID}, &list))
	if len(list) != 1 || list[0].ID != review.ID || list[0].Stale {
		t.Fatalf("list: %+v", list)
	}
	writeFile(t, wt, "a.txt", "one\nTwo\nthree\n")
	var shown AgentReviewView
	must(t, call(t, dir, "review.agent.show", idParams{ID: review.ID}, &shown))
	if !shown.Stale || shown.Findings != review.Findings {
		t.Fatalf("after an edit: %+v", shown)
	}

	// A change made while the agent reviews leaves the result stale at once.
	p.mu.Lock()
	p.Touch = "b.txt"
	p.mu.Unlock()
	events, err = reviewEvents(t, dir, task.ID, nil)
	must(t, err)
	if last := events[len(events)-1].Review; last == nil || !last.Stale || last.State != "completed" {
		t.Fatalf("review during an edit: %+v", events[len(events)-1])
	}
	if err := call(t, dir, "review.agent.show", idParams{ID: 99}, nil); errCode(err) != "not_found" {
		t.Fatalf("show unknown: %v", err)
	}
}
