package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/supervisor"
)

func TestCopyCommands(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("copy", "preview", "1"); err != nil || !strings.Contains(out, "No files to copy.") {
		t.Fatalf("none: %v\n%s", err, out)
	}
	raw, _, err := execute("config", "1", "--json")
	var c supervisor.RepoConfig
	if err != nil || json.Unmarshal([]byte(raw), &c) != nil {
		t.Fatalf("config: %v", err)
	}
	root := filepath.Dir(filepath.Dir(c.SharedPath))
	if err := os.MkdirAll(filepath.Dir(c.SharedPath), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{c.SharedPath: `{"version": 1, "copy": [".env", "*.local"]}`, filepath.Join(root, ".env"): "A=1\n"} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	out, _, err := execute("copy", "preview", "1")
	if err != nil || !strings.Contains(out, "Repo 1 copies into each new worktree:") || !strings.Contains(out, ".env     4 B") ||
		!strings.Contains(out, "*.local  nothing found") || !strings.Contains(out, "agent can read") || !strings.Contains(out, "Not trusted") {
		t.Fatalf("preview: %v\n%s", err, out)
	}
	if _, _, err := execute("copy", "1"); err == nil || !strings.Contains(err.Error(), "narby scripts trust 1") {
		t.Fatalf("untrusted copy: %v", err)
	}
	out, _, err = execute("scripts", "1")
	if err != nil || !strings.Contains(out, "No scripts.") || !strings.Contains(out, "Files copied into each new worktree") || !strings.Contains(out, "  *.local") {
		t.Fatalf("scripts: %v\n%s", err, out)
	}
	trust := strings.Fields(out[strings.LastIndex(out, "narby scripts trust"):])
	if _, _, err := execute(trust[1:]...); err != nil {
		t.Fatalf("trust: %v", err)
	}
	if out, _, err := execute("copy", "1"); err != nil || out != "Copied 1 file (.env) into the worktree; the agent can read them.\n" {
		t.Fatalf("copy: %v %q", err, out)
	}
	if out, _, err := execute("copy", "1"); err != nil || out != "Kept 1 file the worktree has already (.env).\n" {
		t.Fatalf("copy again: %v %q", err, out)
	}
	if out, _, err := execute("copy", "1", "--force"); err != nil || !strings.HasPrefix(out, "Copied 1 file") {
		t.Fatalf("forced: %v %q", err, out)
	}
}
