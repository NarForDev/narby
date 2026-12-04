// Package github runs the GitHub CLI (gh) with the user's own sign-in. Narby
// stores no GitHub credentials and never reads gh's: gh authenticates each
// request itself. Commands run without a shell or prompts, against an
// explicit repository, with bounded time and output, and their JSON output is
// parsed. Finding gh is not being signed in: Find and AuthStatus are separate.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/proc"
)

const (
	DefaultTimeout = 30 * time.Second
	maxStdout      = 4 << 20
	maxStderr      = 8 << 10
)

var (
	// ErrNotInstalled means no gh executable was found.
	ErrNotInstalled = errors.New("the GitHub CLI (gh) is not installed")
	// ErrNotGitHub means a remote URL does not name a GitHub repository.
	ErrNotGitHub = errors.New("not a GitHub repository URL")
)

// Error is a gh command that ran and failed. Stderr has secret-shaped text
// removed.
type Error struct {
	Args     []string
	ExitCode int
	Stderr   string
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", e.ExitCode)
	}
	return "gh " + strings.Join(e.Args, " ") + ": " + msg
}

// Client runs gh. The zero value runs "gh" found on PATH.
type Client struct {
	Path    string        // the gh executable; "" for "gh" on PATH
	Timeout time.Duration // per command; 0 for DefaultTimeout
}

// Find returns the gh executable's path. It runs nothing, so it says nothing
// about whether gh is signed in.
func (c Client) Find() (string, error) {
	name := c.Path
	if name == "" {
		name = "gh"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%w (%v)", ErrNotInstalled, err)
	}
	return path, nil
}

// Repo is a GitHub repository. Host is "github.com" or a GitHub Enterprise host.
type Repo struct {
	Host  string `json:"host"`
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// String is the [HOST/]OWNER/REPO form gh's --repo flag takes.
func (r Repo) String() string {
	if r.Host == "" || strings.EqualFold(r.Host, "github.com") {
		return r.Owner + "/" + r.Name
	}
	return r.Host + "/" + r.Owner + "/" + r.Name
}

var (
	scpURL   = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+@)?([A-Za-z0-9.-]+):([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)
	fullURL  = regexp.MustCompile(`^(?:https?|ssh|git)://(?:[^@/]+@)?([A-Za-z0-9.-]+)(?::\d+)?/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)
	nameRule = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// ParseRemote reads the repository from a git remote URL such as
// https://github.com/owner/name.git or git@github.com:owner/name.git. Hosts
// other than github.com are accepted only if their name contains "github",
// since gh cannot talk to other forges.
func ParseRemote(url string) (Repo, error) {
	var m []string
	if m = fullURL.FindStringSubmatch(url); m == nil {
		if strings.Contains(url, "://") {
			return Repo{}, fmt.Errorf("%w: %s", ErrNotGitHub, redactURL(url))
		}
		m = scpURL.FindStringSubmatch(url)
	}
	if m == nil || !strings.Contains(strings.ToLower(m[1]), "github") || m[2] == "." || m[2] == ".." || m[3] == "." || m[3] == ".." {
		return Repo{}, fmt.Errorf("%w: %s", ErrNotGitHub, redactURL(url))
	}
	return Repo{Host: strings.ToLower(m[1]), Owner: m[2], Name: m[3]}, nil
}

// redactURL removes any credentials from a URL before it is shown.
func redactURL(url string) string {
	scheme, rest, ok := strings.Cut(url, "://")
	if !ok {
		return url
	}
	if at := strings.LastIndex(strings.SplitN(rest, "/", 2)[0], "@"); at >= 0 {
		rest = rest[at+1:]
	}
	return scheme + "://" + rest
}

// Auth is whether gh is signed in to a host, as `gh auth status` reports it.
type Auth struct {
	Host     string `json:"host"`
	SignedIn bool   `json:"signed_in"`
	Login    string `json:"login,omitempty"`
	// Detail explains why gh is not signed in; "" when it is.
	Detail string `json:"detail,omitempty"`
}

// AuthStatus asks gh whether its active account for host is signed in. Only
// the state and login are read: gh's JSON never includes the token without
// --show-token, which Narby never passes.
func (c Client) AuthStatus(ctx context.Context, host string) (Auth, error) {
	if host == "" {
		host = "github.com"
	}
	out, err := c.run(ctx, nil, "auth", "status", "--active", "--hostname", host, "--json", "hosts")
	if err != nil {
		return Auth{}, err
	}
	var status struct {
		Hosts map[string][]struct {
			State  string `json:"state"`
			Active bool   `json:"active"`
			Login  string `json:"login"`
			Error  string `json:"error"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(out, &status); err != nil {
		return Auth{}, fmt.Errorf("gh auth status: unexpected output: %w", err)
	}
	auth := Auth{Host: host, Detail: "gh has no account for " + host + "; run `gh auth login`"}
	for _, account := range status.Hosts[host] {
		if !account.Active {
			continue
		}
		auth.Login = account.Login
		if account.State == "success" {
			auth.SignedIn, auth.Detail = true, ""
		} else {
			auth.Detail = fmt.Sprintf("gh's account %s on %s is not usable (%s); run `gh auth login`", account.Login, host, account.State)
		}
	}
	return auth, nil
}

// Run runs gh with args against repo and returns its standard output. args
// are passed as they are, so they must not contain "--": --repo is added at
// the end. stdin, if not nil, is gh's standard input (for --body-file -).
func (c Client) Run(ctx context.Context, repo Repo, stdin io.Reader, args ...string) ([]byte, error) {
	if repo.Owner == "" || repo.Name == "" {
		return nil, errors.New("gh: no repository given")
	}
	for _, a := range args {
		if a == "--" {
			return nil, errors.New(`gh: arguments must not contain "--"`)
		}
	}
	return c.run(ctx, stdin, append(args, "--repo", repo.String())...)
}

// RunJSON runs gh like Run and decodes its standard output into v.
func (c Client) RunJSON(ctx context.Context, repo Repo, v any, args ...string) error {
	out, err := c.Run(ctx, repo, nil, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("gh %s: unexpected output: %w", strings.Join(args, " "), err)
	}
	return nil
}

// run runs gh without a shell, prompts, colour or update checks, killing it
// and everything it started after the timeout.
func (c Client) run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	path, err := c.Find()
	if err != nil {
		return nil, err
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	cmd := exec.Command(path, args...)
	cmd.Env = append(os.Environ(),
		"GH_PROMPT_DISABLED=1",
		"GH_NO_UPDATE_NOTIFIER=1",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER=1",
		"GH_SPINNER_DISABLED=1",
		"NO_COLOR=1",
		"CLICOLOR=0",
	)
	cmd.Stdin = stdin
	noConsole(cmd)
	stdout := &capped{limit: maxStdout}
	stderr := &capped{limit: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	tree, err := proc.Start(cmd)
	if err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- tree.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err = <-done:
	case <-timer.C:
		tree.Kill()
		<-done
		return nil, fmt.Errorf("gh %s: timed out after %s", strings.Join(args, " "), timeout)
	case <-ctx.Done():
		tree.Kill()
		<-done
		return nil, fmt.Errorf("gh %s: %w", strings.Join(args, " "), ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.buf.Bytes(), &Error{Args: args, ExitCode: exit.ExitCode(), Stderr: redact(stderr.buf.String())}
	}
	if err != nil {
		return nil, err
	}
	if stdout.exceeded {
		return nil, fmt.Errorf("gh %s: output exceeded %d bytes", strings.Join(args, " "), maxStdout)
	}
	return stdout.buf.Bytes(), nil
}

// tokenShaped matches GitHub token formats, in case an error ever echoes one.
var tokenShaped = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`)

func redact(s string) string { return tokenShaped.ReplaceAllString(s, "[redacted]") }

// capped keeps output up to limit and records whether more was written. The
// buffer is a named field so io.Copy cannot bypass Write through ReadFrom.
type capped struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (c *capped) Write(p []byte) (int, error) {
	keep := p
	if room := c.limit - c.buf.Len(); len(p) > room {
		c.exceeded = true
		keep = p[:max(room, 0)]
	}
	c.buf.Write(keep)
	return len(p), nil
}
