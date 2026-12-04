package supervisor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/codex"
	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/github/ghtest"
	"github.com/NarForDev/narby/internal/store"
)

func TestMain(m *testing.M) {
	codextest.Main()
	ghtest.Main()
	os.Exit(m.Run())
}

// serveWithCodex runs a supervisor in dir whose app-server is command.
func serveWithCodex(t *testing.T, dir string, command []string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Dir: dir, Version: "test", Codex: command, Ollama: "http://127.0.0.1:1"})
	}()
	t.Cleanup(func() { cancel(); <-done })
	status(t, dir, func() error { return nil })
}

func TestCodexSignInLifecycle(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{StateFile: filepath.Join(t.TempDir(), "state")}))

	var st CodexStatus
	must(t, call(t, dir, "codex.status", nil, &st))
	if st.SignedIn || st.Account != nil || st.Version != "0.159.2" {
		t.Fatalf("status: %+v", st)
	}
	var started CodexLoginStart
	must(t, call(t, dir, "codex.login.start", loginStartParams{}, &started))
	if started.Login == nil || started.Login.AuthURL == "" || started.Status != nil {
		t.Fatalf("start: %+v", started)
	}
	must(t, call(t, dir, "codex.login.wait", loginWaitParams{ID: started.Login.ID}, &st))
	if !st.SignedIn || st.Account.Plan != "plus" {
		t.Fatalf("after sign-in: %+v", st)
	}

	started = CodexLoginStart{}
	must(t, call(t, dir, "codex.login.start", loginStartParams{DeviceCode: true}, &started))
	if started.Login != nil || started.Status == nil || !started.Status.SignedIn {
		t.Fatalf("signed-in start: %+v", started)
	}
	must(t, call(t, dir, "codex.logout", nil, &st))
	if st.SignedIn {
		t.Fatalf("after logout: %+v", st)
	}
	if err := call(t, dir, "codex.login.wait", loginWaitParams{ID: "other"}, nil); errCode(err) != "not_found" {
		t.Fatalf("unknown sign-in: %v", err)
	}
}

func TestCodexSignInFailureIsReported(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{LoginError: "access denied"}))
	var started CodexLoginStart
	must(t, call(t, dir, "codex.login.start", loginStartParams{}, &started))
	err := call(t, dir, "codex.login.wait", loginWaitParams{ID: started.Login.ID}, nil)
	if errCode(err) != "login_failed" || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("got %v", err)
	}
}

func TestPendingSignInKeepsSupervisorBusyUntilReplaced(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{LoginPending: true}))
	var first CodexLoginStart
	must(t, call(t, dir, "codex.login.start", loginStartParams{}, &first))
	if st := status(t, dir, func() error { return nil }); st.Operations != 1 {
		t.Fatalf("operations: %d", st.Operations)
	}
	waited := make(chan error, 1)
	go func() { waited <- call(t, dir, "codex.login.wait", loginWaitParams{ID: first.Login.ID}, nil) }()

	var second CodexLoginStart
	must(t, call(t, dir, "codex.login.start", loginStartParams{}, &second))
	if second.Login.ID == first.Login.ID {
		t.Fatal("sign-in ids repeat")
	}
	// The waiter is cancelled if it arrived first, or finds no such sign-in.
	if err := <-waited; errCode(err) != "not_found" && (errCode(err) != "login_failed" || !strings.Contains(err.Error(), "cancelled")) {
		t.Fatalf("replaced sign-in: %v", err)
	}
	if st := status(t, dir, func() error { return nil }); st.Operations != 1 {
		t.Fatalf("operations after replacement: %d", st.Operations)
	}
}

func TestMissingCodexIsReported(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, []string{"narby-no-such-codex"})
	if err := call(t, dir, "codex.status", nil, nil); errCode(err) != "codex_missing" {
		t.Fatalf("got %v", err)
	}
}

func TestFinishLoginReportsCancellationAndExit(t *testing.T) {
	srv, err := codex.Start(context.Background(), codex.Options{Command: codextest.Command(t, codextest.Options{})})
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := finishLogin(ctx, srv, nil, "x"); errCode(err) != "login_failed" || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("cancelled: %v", err)
	}
	srv.Close()
	if _, err := finishLogin(context.Background(), srv, nil, "x"); err == nil || !strings.Contains(err.Error(), "exited during sign-in") {
		t.Fatalf("exited: %v", err)
	}
}

func TestChatTurnWithApprovalOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	if err := call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "hello"}, nil); errCode(err) != "conflict" {
		t.Fatalf("turn on a backlog task: %v", err)
	}
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if err := call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "  "}, nil); errCode(err) != "bad_request" {
		t.Fatalf("empty message: %v", err)
	}

	var started agent.Started
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "run the tests"}, &started))
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	var seen []string
	var approvalID int64
	err = client.Stream(context.Background(), "session.follow", followParams{Task: task.ID, After: started.After}, func(raw json.RawMessage) error {
		var e store.Event
		must(t, json.Unmarshal(raw, &e))
		seen = append(seen, e.Type)
		if e.Type != "approval" {
			return nil
		}
		var pending []store.Approval
		must(t, call(t, dir, "approval.list", nil, &pending))
		if len(pending) != 1 || pending[0].TaskTitle != "Fix" || pending[0].Detail != "go test ./..." {
			t.Errorf("pending: %+v", pending)
		}
		approvalID = pending[0].ID
		if err := call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID}, nil); errCode(err) != "conflict" {
			t.Errorf("removed a worktree mid-turn: %v", err)
		}
		if err := call(t, dir, "task.done", idParams{ID: task.ID}, nil); errCode(err) != "conflict" {
			t.Errorf("finished a task mid-turn: %v", err)
		}
		if err := call(t, dir, "approval.decide", decideParams{ID: approvalID, Decision: "maybe"}, nil); errCode(err) != "bad_request" {
			t.Errorf("bad decision: %v", err)
		}
		var decided store.Approval
		must(t, call(t, dir, "approval.decide", decideParams{ID: approvalID, Decision: "accept"}, &decided))
		if decided.State != "accepted" {
			t.Errorf("decided: %+v", decided)
		}
		return nil
	})
	must(t, err)
	if got := strings.Join(seen, " "); !strings.Contains(got, "approval approval.decided command") || !strings.HasSuffix(got, "turn.completed") {
		t.Fatalf("events: %s", got)
	}
	if err := call(t, dir, "approval.decide", decideParams{ID: approvalID, Decision: "accept"}, nil); errCode(err) != "conflict" {
		t.Fatalf("decided twice: %v", err)
	}
	if err := call(t, dir, "approval.decide", decideParams{ID: 999, Decision: "accept"}, nil); errCode(err) != "not_found" {
		t.Fatalf("unknown approval: %v", err)
	}
	must(t, call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID}, nil)) // allowed once the turn ended
}

func TestStopTurnOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if err := call(t, dir, "turn.stop", taskParams{Task: task.ID}, nil); errCode(err) != "conflict" {
		t.Fatalf("stop with no turn: %v", err)
	}
	if err := call(t, dir, "turn.stop", taskParams{Task: 999}, nil); errCode(err) != "not_found" {
		t.Fatalf("stop on an unknown task: %v", err)
	}
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "wait for me"}, nil))
	var stopped Stopped
	must(t, call(t, dir, "turn.stop", taskParams{Task: task.ID}, &stopped))
	if stopped != (Stopped{Task: task.ID, State: "interrupted"}) {
		t.Fatalf("stopped: %+v", stopped)
	}
	if st := status(t, dir, func() error { return nil }); st.Operations != 0 {
		t.Fatalf("operations after stop: %d", st.Operations)
	}
	must(t, call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID}, nil))
}
