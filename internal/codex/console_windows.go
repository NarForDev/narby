package codex

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// noConsole starts codex without a console window. The supervisor runs
// detached, and codex on Windows is usually an npm .cmd shim.
func noConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
