//go:build unix

package codex

import "os/exec"

func noConsole(*exec.Cmd) {}
