package supervisor

import (
	"os"
	"os/exec"
)

const maxLogBytes = 1 << 20

// Launch starts `suki supervisor run` for dir as a detached background
// process. Its stdout and stderr, including any Go runtime crash trace, go to
// supervisor.log, which is truncated once it exceeds 1 MiB.
func Launch(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if info, err := os.Stat(logPath(dir)); err == nil && info.Size() > maxLogBytes {
		flags |= os.O_TRUNC
	}
	logFile, err := os.OpenFile(logPath(dir), flags, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close() // the child keeps its own handle
	command := func() *exec.Cmd {
		cmd := exec.Command(exe, "supervisor", "run")
		cmd.Env = append(os.Environ(), "SUKI_STATE_DIR="+dir)
		cmd.Stdout, cmd.Stderr = logFile, logFile
		return cmd
	}
	cmd, err := startDetached(command)
	if err != nil {
		return err
	}
	return cmd.Process.Release()
}
