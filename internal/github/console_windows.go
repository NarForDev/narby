package github

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// noConsole starts gh without a console. The supervisor runs detached, so
// otherwise Windows creates a console for every gh process, and that
// intermittently fails with STATUS_DLL_INIT_FAILED (0xC0000142).
func noConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
