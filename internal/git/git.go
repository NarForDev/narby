// Package git runs the installed git executable for the supervisor. Commands
// run without a shell, never prompt, are bounded in time and output, and are
// killed with every process they started (hooks, credential helpers) on timeout.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/proc"
)

const (
	DefaultTimeout = time.Minute
	maxStdout      = 4 << 20
	maxStderr      = 8 << 10
)

// Error is a git command that ran and failed.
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
	return "git " + strings.Join(e.Args, " ") + ": " + msg
}

// Run runs git in dir and returns its standard output.
func Run(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	out, _, err := run(ctx, dir, timeout, options{}, args...)
	return out, err
}

// options adjust one git command.
type options struct {
	env      []string  // added to the environment
	stdin    io.Reader // nil for none
	truncate bool      // keep the first maxStdout bytes instead of failing
	stdout   io.Writer // if set, receives all output, which run then does not return
}

// run runs git and reports whether its output was truncated.
func run(ctx context.Context, dir string, timeout time.Duration, opts options, args ...string) (string, bool, error) {
	// fsmonitor runs a configured program on most commands; an agent able
	// to change a worktree's config could otherwise make Narby itself run
	// one. Hooks are unaffected: they run as they would for plain git.
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0", // fail instead of waiting for a password
		"GCM_INTERACTIVE=never", // same for Git Credential Manager
		"GIT_OPTIONAL_LOCKS=0",  // reads never contend with the user's git
		"LC_ALL=C",              // stable, parseable messages
	)
	cmd.Env = append(cmd.Env, opts.env...)
	cmd.Stdin = opts.stdin
	noConsole(cmd)
	stdout := &capped{limit: maxStdout}
	stderr := &tail{limit: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if opts.stdout != nil {
		cmd.Stdout = opts.stdout
	}
	tree, err := proc.Start(cmd)
	if err != nil {
		return "", false, err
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
		return "", false, fmt.Errorf("git %s: timed out after %s", strings.Join(args, " "), timeout)
	case <-ctx.Done():
		tree.Kill()
		<-done
		return "", false, fmt.Errorf("git %s: %w", strings.Join(args, " "), ctx.Err())
	}
	if stdout.exceeded && !opts.truncate {
		return "", false, fmt.Errorf("git %s: output exceeded %d bytes", strings.Join(args, " "), maxStdout)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", false, &Error{Args: args, ExitCode: exit.ExitCode(), Stderr: stderr.String()}
	}
	return stdout.String(), stdout.exceeded, err
}

// exitCode reports the exit code of a failed git command, or -1.
func exitCode(err error) int {
	var gitErr *Error
	if errors.As(err, &gitErr) {
		return gitErr.ExitCode
	}
	return -1
}

// capped keeps output up to limit and records whether more was written. The
// buffer is a named field, not embedded: an embedded bytes.Buffer would expose
// ReadFrom, which io.Copy (used by os/exec) prefers over Write, bypassing the limit.
type capped struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

// Write discards the excess but reports full success, so git is drained
// rather than blocked or killed mid-write.
func (c *capped) Write(p []byte) (int, error) {
	keep := p
	if room := c.limit - c.buf.Len(); len(p) > room {
		c.exceeded = true
		keep = p[:max(room, 0)]
	}
	c.buf.Write(keep)
	return len(p), nil
}

func (c *capped) String() string { return c.buf.String() }

// tail keeps the last limit bytes, where git puts its error message.
type tail struct {
	buf   []byte
	limit int
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if extra := len(t.buf) - t.limit; extra > 0 {
		t.buf = t.buf[extra:]
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.buf) }
