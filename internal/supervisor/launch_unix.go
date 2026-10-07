//go:build unix

package supervisor

import (
	"os/exec"
	"syscall"
)

// startDetached starts the supervisor in a new session, detached from the
// caller's terminal.
func startDetached(command func() *exec.Cmd) (*exec.Cmd, error) {
	cmd := command()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, cmd.Start()
}
