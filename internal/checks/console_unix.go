//go:build unix

package checks

import "os/exec"

func noConsole(*exec.Cmd) {}
