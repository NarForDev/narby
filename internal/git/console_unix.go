//go:build unix

package git

import "os/exec"

func noConsole(*exec.Cmd) {}
