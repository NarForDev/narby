package claude

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// noConsole starts claude without a console window. The supervisor runs
// detached, and claude may be a .cmd shim.
func noConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
