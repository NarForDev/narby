package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/NarForDev/suki/internal/codex"
	"github.com/NarForDev/suki/internal/ipc"
)

const (
	codexTimeout = 30 * time.Second
	// LoginTimeout is how long a started sign-in waits to be completed.
	LoginTimeout = 10 * time.Minute
)

// CodexStatus is what Codex reports about its sign-in. Suki never sees the
// credentials themselves.
type CodexStatus struct {
	Version  string        `json:"version"`
	SignedIn bool          `json:"signed_in"`
	Account  *CodexAccount `json:"account"`
}

type CodexAccount struct {
	Type  string `json:"type"`
	Email string `json:"email,omitempty"`
	Plan  string `json:"plan,omitempty"`
}

// CodexLogin is a started sign-in: open AuthURL, or enter UserCode at
// VerificationURL.
type CodexLogin struct {
	ID              string `json:"id"`
	AuthURL         string `json:"auth_url,omitempty"`
	VerificationURL string `json:"verification_url,omitempty"`
	UserCode        string `json:"user_code,omitempty"`
}

// CodexLoginStart is the reply to codex.login.start: Status if already
// signed in, otherwise Login.
type CodexLoginStart struct {
	Status *CodexStatus `json:"status,omitempty"`
	Login  *CodexLogin  `json:"login,omitempty"`
}

type loginStartParams struct {
	DeviceCode bool `json:"device_code"`
}

type loginWaitParams struct {
	ID string `json:"id"`
}

// signIn is a sign-in in progress. Its app-server stays running until the
// sign-in completes, fails, times out, or is replaced.
type signIn struct {
	id     string
	cancel context.CancelFunc
	done   chan struct{} // closed once status and err are set
	status CodexStatus
	err    error
}

func (s *supervisor) codexHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"codex.status":      func(json.RawMessage) (any, error) { return s.codexStatus() },
		"codex.login.start": with(s.startLogin),
		"codex.login.wait":  with(s.waitLogin),
		"codex.logout":      func(json.RawMessage) (any, error) { return s.codexLogout() },
	}
}

func (s *supervisor) codexCommand() []string {
	if len(s.cfg.Codex) > 0 {
		return s.cfg.Codex
	}
	return codex.DefaultCommand
}

func (s *supervisor) startCodex(ctx context.Context, notify func(codex.Notification)) (*codex.Server, error) {
	return codex.Start(ctx, s.codexCommand(), s.cfg.Version, notify)
}

func readStatus(ctx context.Context, srv *codex.Server) (CodexStatus, error) {
	st, err := srv.Account(ctx)
	if err != nil {
		return CodexStatus{}, err
	}
	status := CodexStatus{Version: srv.Version, SignedIn: st.Account != nil}
	if a := st.Account; a != nil {
		status.Account = &CodexAccount{Type: a.Type, Email: a.Email, Plan: a.PlanType}
	}
	return status, nil
}

func (s *supervisor) codexStatus() (CodexStatus, error) {
	ctx, cancel := context.WithTimeout(s.ops, codexTimeout)
	defer cancel()
	srv, err := s.startCodex(ctx, nil)
	if err != nil {
		return CodexStatus{}, err
	}
	defer srv.Close()
	return readStatus(ctx, srv)
}

func (s *supervisor) codexLogout() (CodexStatus, error) {
	ctx, cancel := context.WithTimeout(s.ops, codexTimeout)
	defer cancel()
	srv, err := s.startCodex(ctx, nil)
	if err != nil {
		return CodexStatus{}, err
	}
	defer srv.Close()
	if err := srv.Logout(ctx); err != nil {
		return CodexStatus{}, err
	}
	return readStatus(ctx, srv)
}

// startLogin starts a sign-in, replacing any in progress, and returns at once
// with the URL or code for the user. codex.login.wait reports the outcome.
func (s *supervisor) startLogin(p loginStartParams) (any, error) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.login != nil {
		s.login.cancel()
		<-s.login.done
		s.login = nil
	}

	completed := make(chan codex.LoginCompleted, 1)
	ctx, cancel := context.WithTimeout(s.ops, codexTimeout)
	defer cancel()
	srv, err := s.startCodex(ctx, func(n codex.Notification) {
		if done, ok := codex.ParseLoginCompleted(n); ok {
			select {
			case completed <- done:
			default:
			}
		}
	})
	if err != nil {
		return nil, err
	}
	status, err := readStatus(ctx, srv)
	if err != nil || status.SignedIn {
		srv.Close()
		if err != nil {
			return nil, err
		}
		return CodexLoginStart{Status: &status}, nil
	}
	login, err := srv.StartLogin(ctx, p.DeviceCode)
	if err != nil {
		srv.Close()
		return nil, err
	}

	waitCtx, stop := context.WithTimeout(s.ops, LoginTimeout)
	l := &signIn{id: login.LoginID, cancel: stop, done: make(chan struct{})}
	finished := s.track() // a sign-in in progress keeps the supervisor running
	go func() {
		defer finished()
		defer close(l.done)
		defer srv.Close()
		defer stop()
		l.status, l.err = finishLogin(waitCtx, srv, completed, login.LoginID)
	}()
	s.login = l
	return CodexLoginStart{Login: &CodexLogin{
		ID: login.LoginID, AuthURL: login.AuthURL, VerificationURL: login.VerificationURL, UserCode: login.UserCode,
	}}, nil
}

func finishLogin(ctx context.Context, srv *codex.Server, completed <-chan codex.LoginCompleted, id string) (CodexStatus, error) {
	for {
		select {
		case done := <-completed:
			if done.LoginID != "" && done.LoginID != id {
				continue // an older sign-in's outcome
			}
			if !done.Success {
				return CodexStatus{}, ipc.Errorf("login_failed", "sign-in failed: %s", done.Error)
			}
			readCtx, cancel := context.WithTimeout(context.Background(), codexTimeout)
			defer cancel()
			return readStatus(readCtx, srv)
		case <-srv.Done():
			return CodexStatus{}, fmt.Errorf("codex exited during sign-in: %w", srv.Err())
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return CodexStatus{}, ipc.Errorf("login_failed", "sign-in was not completed within %s", LoginTimeout)
			}
			return CodexStatus{}, ipc.Errorf("login_failed", "sign-in was cancelled")
		}
	}
}

// waitLogin waits for the sign-in started with id to finish.
func (s *supervisor) waitLogin(p loginWaitParams) (any, error) {
	s.loginMu.Lock()
	l := s.login
	s.loginMu.Unlock()
	if l == nil || l.id != p.ID {
		return nil, ipc.Errorf("not_found", "no sign-in %q; run `suki codex login` again", p.ID)
	}
	<-l.done
	return l.status, l.err
}
