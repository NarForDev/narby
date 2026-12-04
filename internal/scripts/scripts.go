// Package scripts runs a repository's project scripts (setup, cleanup and
// named commands) in a task's worktree: without a shell, with the configured
// environment, as one process tree, with a timeout.
package scripts

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/proc"
)

// MaxOutput is how much of a script's output a Result keeps: the end.
const MaxOutput = 64 << 10

// Command is one script run.
type Command struct {
	Argv    []string
	Dir     string
	Env     []string // the complete environment, as for exec.Cmd
	Timeout time.Duration
}

// Result is how a script run ended.
type Result struct {
	State    string // passed, failed, timed_out or error
	ExitCode *int   // nil unless the command exited by itself
	Output   string // the last MaxOutput bytes of stdout and stderr
	Duration time.Duration
}

// Run runs c and waits for it, killing it and everything it started when
// its timeout passes or ctx ends. A command that cannot start, or is
// cancelled, ends as "error" with the reason in Output.
func Run(ctx context.Context, c Command) Result {
	start := time.Now()
	cmd := exec.Command(c.Argv[0], c.Argv[1:]...)
	cmd.Dir, cmd.Env = c.Dir, c.Env
	// A background process the script started may hold its output open; once
	// the script itself exits, stop reading after a moment. The tree's Wait
	// then kills what is left.
	cmd.WaitDelay = 2 * time.Second
	noConsole(cmd)
	if err := checkBatchArgs(cmd); err != nil {
		return Result{State: "error", Output: err.Error(), Duration: time.Since(start)}
	}
	out := &tail{limit: MaxOutput}
	cmd.Stdout, cmd.Stderr = out, out
	tree, err := proc.Start(cmd)
	if err != nil {
		return Result{State: "error", Output: err.Error(), Duration: time.Since(start)}
	}
	done := make(chan error, 1)
	go func() { done <- tree.Wait() }()
	timer := time.NewTimer(c.Timeout)
	defer timer.Stop()
	var state, reason string
	select {
	case err = <-done:
	case <-timer.C:
		tree.Kill()
		<-done
		state, reason = "timed_out", "\n[narby: killed after "+c.Timeout.String()+"]\n"
	case <-ctx.Done():
		tree.Kill()
		<-done
		state, reason = "error", "\n[narby: cancelled]\n"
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
			r.State, reason = "error", "\n[narby: "+err.Error()+"]\n"
		}
	}
	out.Write([]byte(reason))
	r.Output = out.String()
	return r
}

// checkBatchArgs refuses to run a .bat or .cmd file with arguments cmd.exe
// would interpret: Windows runs them through cmd.exe, so despite os/exec's
// quoting such an argument could run another command.
func checkBatchArgs(cmd *exec.Cmd) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	path := cmd.Path
	if !filepath.IsAbs(path) && cmd.Dir != "" {
		path = filepath.Join(cmd.Dir, path) // os/exec resolves it there when starting
	}
	if found, err := exec.LookPath(path); err == nil {
		path = found // with the extension os/exec adds
	}
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".bat" && ext != ".cmd" {
		return nil
	}
	for _, arg := range cmd.Args[1:] {
		if strings.ContainsAny(arg, "\"&|<>^%!\r\n") {
			return fmt.Errorf("refusing to run %s with the argument %q: cmd.exe, which runs .bat and .cmd files, would interpret its characters (any of \" & | < > ^ %% ! or a line break)", filepath.Base(path), arg)
		}
	}
	return nil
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
