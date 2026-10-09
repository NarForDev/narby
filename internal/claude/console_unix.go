//go:build unix

package claude

import "os/exec"

func noConsole(*exec.Cmd) {}
