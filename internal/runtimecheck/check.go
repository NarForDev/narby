package runtimecheck

import "os/exec"

type Check struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
}

// Inspect only resolves executable locations. It does not execute programs,
// inspect credentials, contact providers, or start an Ollama server.
func Inspect() []Check {
	names := []string{"git", "claude", "codex", "ollama", "gh", "rg"}
	checks := make([]Check, 0, len(names))
	for _, name := range names {
		path, err := exec.LookPath(name)
		checks = append(checks, Check{Name: name, Installed: err == nil, Path: path})
	}
	return checks
}
