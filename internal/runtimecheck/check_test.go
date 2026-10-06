package runtimecheck

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInspectDistinguishesInstalledFromMissingWithoutExecuting(t *testing.T) {
	dir := t.TempDir()
	name := "git"
	if runtime.GOOS == "windows" {
		name += ".exe"
		t.Setenv("PATHEXT", ".EXE")
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("This is not executable code."), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	checks := Inspect()
	seenGit, seenClaude := false, false
	for _, check := range checks {
		switch check.Name {
		case "git":
			seenGit = true
			if !check.Installed || check.Path != path {
				t.Fatalf("installed git not detected: %+v", check)
			}
		case "claude":
			seenClaude = true
			if check.Installed || check.Path != "" {
				t.Fatalf("missing claude reported installed: %+v", check)
			}
		}
	}
	if !seenGit || !seenClaude {
		t.Fatal("required runtime checks missing")
	}
}
