//go:build unix

package proc

import (
	"os/exec"
	"sync"
	"syscall"
)

// Tree is a started command whose descendants share one process group.
// Unlike Windows, descendants are not killed automatically if the owner
// crashes; Unix support is not claimed until that gap is closed and tested.
type Tree struct {
	cmd    *exec.Cmd
	mu     sync.Mutex
	closed bool
}

// Start starts cmd as the leader of a new process group.
func Start(cmd *exec.Cmd) (*Tree, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Tree{cmd: cmd}, nil
}

// Kill terminates every process in the group. It is safe after Wait.
func (t *Tree) Kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	return syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
}

// Wait waits for the started command to exit, then kills any descendants
// still running so no process outlives its task.
func (t *Tree) Wait() error {
	err := t.cmd.Wait()
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.closed = true
		_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	}
	return err
}
