// Package checks runs a repository's checks (tests, builds, linters) in a
// task's worktree: without a shell, as one process tree, with a timeout, and
// keeping the end of their output.
package checks

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/NarForDev/suki/internal/proc"
)

// MaxOutput is how much of a check's output is kept: the end, where test
// failures and build errors are reported.
const MaxOutput = 64 << 10

// Result is how a check run ended.
type Result struct {
	State    string // passed, failed, timed_out or error
	ExitCode *int   // nil unless the command exited by itself
	Output   string // the last MaxOutput bytes of stdout and stderr
	Duration time.Duration
}

// Run runs argv in dir and waits for it, killing it and everything it
// started when timeout passes or ctx ends. A command that cannot start, or
// is cancelled, ends as "error" with the reason in Output.
func Run(ctx context.Context, dir string, argv []string, timeout time.Duration) Result {
	start := time.Now()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	// A background process the check started may hold its output open; once
	// the check itself exits, stop reading after a moment. The tree's Wait
	// then kills what is left.
	cmd.WaitDelay = 2 * time.Second
	noConsole(cmd)
	out := &tail{limit: MaxOutput}
	cmd.Stdout, cmd.Stderr = out, out
	tree, err := proc.Start(cmd)
	if err != nil {
		return Result{State: "error", Output: err.Error(), Duration: time.Since(start)}
	}
	done := make(chan error, 1)
	go func() { done <- tree.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var state, reason string
	select {
	case err = <-done:
	case <-timer.C:
		tree.Kill()
		<-done
		state, reason = "timed_out", "\n[suki: killed after "+timeout.String()+"]\n"
	case <-ctx.Done():
		tree.Kill()
		<-done
		state, reason = "error", "\n[suki: cancelled]\n"
	}
	r := Result{State: state, Duration: time.Since(start)}
	if state == "" {
		var exit *exec.ExitError
		switch {
		case err == nil, errors.Is(err, exec.ErrWaitDelay): // exited 0; a leftover held the output
			r.State, r.ExitCode = "passed", new(int)
		case errors.As(err, &exit):
			code := exit.ExitCode()
			r.State, r.ExitCode = "failed", &code
		default:
			r.State, reason = "error", "\n[suki: "+err.Error()+"]\n"
		}
	}
	out.Write([]byte(reason))
	r.Output = out.String()
	return r
}

// tail keeps the last limit bytes written to it. Run passes the same tail as
// stdout and stderr, so os/exec writes to it from one goroutine at a time.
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
