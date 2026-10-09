//go:build unix

package scripts

import "os/exec"

func noConsole(*exec.Cmd) {}
