package supervisor

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// startDetached starts the supervisor without a console, outside the caller's
// process group, and (when the caller's job allows it) outside the caller's
// Job Object, so closing the terminal does not kill it.
func startDetached(command func() *exec.Cmd) (*exec.Cmd, error) {
	flags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	cmd := command()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags | windows.CREATE_BREAKAWAY_FROM_JOB, HideWindow: true}
	if err := cmd.Start(); err == nil {
		return cmd, nil
	}
	cmd = command() // breakaway is refused when the job disallows it
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
	return cmd, cmd.Start()
}
