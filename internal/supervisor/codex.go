package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/codex"
	"github.com/NarForDev/narby/internal/ipc"
)

const (
	codexTimeout = 30 * time.Second
	// LoginTimeout is how long a started sign-in waits to be completed.
	LoginTimeout = 10 * time.Minute
)

// CodexStatus is what Codex reports about its sign-in. Narby never sees the
// credentials themselves.
type CodexStatus struct {
	Version  string        `json:"version"`
	SignedIn bool          `json:"signed_in"`
	Account  *CodexAccount `json:"account"`
	// RateLimits are a ChatGPT account's usage limits, as Codex reports
	// them; RateLimitsError says why they could not be read.
	RateLimits      []CodexRateLimit `json:"rate_limits,omitempty"`
	RateLimitsError string           `json:"rate_limits_error,omitempty"`
}

// CodexRateLimit is one metered limit, such as "codex".
type CodexRateLimit struct {
	ID      string             `json:"id"`
	Name    string             `json:"name,omitempty"`
	Windows []CodexLimitWindow `json:"windows"`
}

// CodexLimitWindow is how much of one quota window is used.
type CodexLimitWindow struct {
	UsedPercent   int        `json:"used_percent"`
	WindowMinutes *int64     `json:"window_minutes,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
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
		"codex.status":       func(json.RawMessage) (any, error) { return s.codexStatus() },
		"codex.login.start":  with(s.startLogin),
		"codex.login.wait":   with(s.waitLogin),
		"codex.login.apikey": with(s.loginWithAPIKey),
		"codex.logout":       func(json.RawMessage) (any, error) { return s.codexLogout() },
	}
}

func (s *supervisor) startCodex(ctx context.Context, notify func(codex.Notification)) (*codex.Server, error) {
	return codex.Start(ctx, codex.Options{Command: s.cfg.Codex, NarbyVersion: s.cfg.Version, Notify: notify})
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
	// Usage limits belong to ChatGPT plans; an API key is billed per token.
	if status.Account != nil && status.Account.Type == "chatgpt" {
		limits, err := srv.RateLimits(ctx)
		if err != nil {
			status.RateLimitsError = err.Error()
		} else {
			status.RateLimits = rateLimits(limits)
		}
	}
	return status, nil
}

// rateLimits lists every limit Codex reported, sorted by id.
func rateLimits(r codex.RateLimits) []CodexRateLimit {
	snapshots := r.ByLimitID
	if len(snapshots) == 0 {
		snapshots = map[string]codex.RateLimitSnapshot{"": r.RateLimits}
	}
	var out []CodexRateLimit
	for _, id := range slices.Sorted(maps.Keys(snapshots)) {
		s := snapshots[id]
		limit := CodexRateLimit{ID: id}
		if s.LimitID != nil && *s.LimitID != "" {
			limit.ID = *s.LimitID
		}
		if s.LimitName != nil {
			limit.Name = *s.LimitName
		}
		for _, w := range []*codex.RateLimitWindow{s.Primary, s.Secondary} {
			if w == nil {
				continue
			}
			window := CodexLimitWindow{UsedPercent: w.UsedPercent, WindowMinutes: w.WindowDurationMins}
			if w.ResetsAt != nil {
				at := time.Unix(*w.ResetsAt, 0)
				window.ResetsAt = &at
			}
			limit.Windows = append(limit.Windows, window)
		}
		if len(limit.Windows) > 0 {
			out = append(out, limit)
		}
	}
	return out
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

type apiKeyLoginParams struct {
	APIKey string `json:"api_key"`
}

// loginWithAPIKey hands an API key to Codex's own API-key sign-in,
// replacing any sign-in in progress. Codex stores the key; Narby keeps no
// copy and never logs it. The key never appears in an error returned.
func (s *supervisor) loginWithAPIKey(p apiKeyLoginParams) (any, error) {
	key := strings.TrimSpace(p.APIKey)
	if key == "" {
		return nil, ipc.Errorf("bad_request", "no API key given")
	}
	scrub := func(err error) error {
		if err == nil {
			return nil
		}
		return errors.New(strings.ReplaceAll(err.Error(), key, "[API key]"))
	}
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.login != nil {
		s.login.cancel()
		<-s.login.done
		s.login = nil
	}
	ctx, cancel := context.WithTimeout(s.ops, codexTimeout)
	defer cancel()
	srv, err := s.startCodex(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer srv.Close()
	if err := srv.LoginWithAPIKey(ctx, key); err != nil {
		return nil, ipc.Errorf("login_failed", "Codex did not take the API key: %v", scrub(err))
	}
	status, err := readStatus(ctx, srv)
	return status, scrub(err)
}

// waitLogin waits for the sign-in started with id to finish.
func (s *supervisor) waitLogin(p loginWaitParams) (any, error) {
	s.loginMu.Lock()
	l := s.login
	s.loginMu.Unlock()
	if l == nil || l.id != p.ID {
		return nil, ipc.Errorf("not_found", "no sign-in %q; run `narby codex login` again", p.ID)
	}
	<-l.done
	return l.status, l.err
}
