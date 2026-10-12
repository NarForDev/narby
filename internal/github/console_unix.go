//go:build unix

package github

import "os/exec"

func noConsole(*exec.Cmd) {}
