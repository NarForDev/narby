package codex

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/codex/codextest"
)

func TestMain(m *testing.M) {
	codextest.Main()
	os.Exit(m.Run())
}

func start(t *testing.T, opts codextest.Options, notify func(Notification)) *Server {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Start(ctx, Options{Command: codextest.Command(t, opts), NarbyVersion: "test", Notify: notify})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestSignInLifecycle(t *testing.T) {
	completed := make(chan LoginCompleted, 1)
	s := start(t, codextest.Options{}, func(n Notification) {
		if done, ok := ParseLoginCompleted(n); ok {
			completed <- done
		}
	})
	if s.Version != "0.159.2" {
		t.Fatalf("version %q", s.Version)
	}
	ctx := context.Background()
	status, err := s.Account(ctx)
	if err != nil || status.Account != nil || !status.RequiresOpenAIAuth {
		t.Fatalf("signed out: %+v %v", status, err)
	}
	login, err := s.StartLogin(ctx, false)
	if err != nil || login.AuthURL == "" || login.LoginID == "" {
		t.Fatalf("login: %+v %v", login, err)
	}
	if done := <-completed; !done.Success || done.LoginID != login.LoginID {
		t.Fatalf("completed: %+v", done)
	}
	status, err = s.Account(ctx)
	if err != nil || status.Account == nil || status.Account.Type != "chatgpt" || status.Account.PlanType != "plus" {
		t.Fatalf("signed in: %+v %v", status, err)
	}
	if err := s.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if status, _ := s.Account(ctx); status.Account != nil {
		t.Fatalf("still signed in: %+v", status.Account)
	}
}

func TestDeviceCodeSignIn(t *testing.T) {
	s := start(t, codextest.Options{}, nil)
	login, err := s.StartLogin(context.Background(), true)
	if err != nil || login.Type != "chatgptDeviceCode" || login.UserCode == "" || login.VerificationURL == "" {
		t.Fatalf("login: %+v %v", login, err)
	}
}

func TestStartRejectsUnsupportedVersions(t *testing.T) {
	for _, version := range []string{"0.158.9", "garbage"} {
		_, err := Start(context.Background(), Options{Command: codextest.Command(t, codextest.Options{Version: version})})
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("version %q: %v", version, err)
		}
	}
}

func TestStartReportsMissingCodex(t *testing.T) {
	if _, err := Start(context.Background(), Options{Command: []string{"narby-no-such-codex"}}); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("got %v", err)
	}
}

func TestCloseEndsProcessAndConnection(t *testing.T) {
	s := start(t, codextest.Options{}, nil)
	s.Close()
	for name, ch := range map[string]<-chan struct{}{"process": s.Exited(), "connection": s.Done()} {
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s still running", name)
		}
	}
	if _, err := s.Account(context.Background()); err == nil {
		t.Fatal("call succeeded after Close")
	}
}

func TestParseVersion(t *testing.T) {
	for v, want := range map[string]bool{
		"0.159.2": true, "1.0.0": true, "0.160.0-alpha.1": true, "0.159.2+build": true,
		"0.159": false, "": false, "a.b.c": false, "1.-1.0": false,
	} {
		if _, ok := parseVersion(v); ok != want {
			t.Errorf("parseVersion(%q) ok=%v, want %v", v, ok, want)
		}
	}
	if checkVersion("0.160.0", "") != nil || checkVersion("1.0.0", "") != nil || checkVersion("0.159.0", "") != nil {
		t.Error("rejected a supported version")
	}
}
