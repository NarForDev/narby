package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/suki/internal/codex"
	"github.com/NarForDev/suki/internal/codex/codextest"
)

func TestMain(m *testing.M) {
	codextest.Main()
	os.Exit(m.Run())
}

// serveWithCodex runs a supervisor in dir whose app-server is command.
func serveWithCodex(t *testing.T, dir string, command []string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Config{Dir: dir, Version: "test", Codex: command}) }()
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
	serveWithCodex(t, dir, []string{"suki-no-such-codex"})
	if err := call(t, dir, "codex.status", nil, nil); errCode(err) != "codex_missing" {
		t.Fatalf("got %v", err)
	}
}

func TestFinishLoginReportsCancellationAndExit(t *testing.T) {
	srv, err := codex.Start(context.Background(), codextest.Command(t, codextest.Options{}), "test", nil)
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
