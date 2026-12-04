package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/supervisor"
)

func TestScriptsCommandsReviewTrustAndRun(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("scripts", "1"); err != nil || !strings.Contains(out, "No scripts.") {
		t.Fatalf("none: %v\n%s", err, out)
	}
	raw, _, err := execute("config", "1", "--json")
	var c supervisor.RepoConfig
	if err != nil || json.Unmarshal([]byte(raw), &c) != nil {
		t.Fatalf("config: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(c.SharedPath), 0o700); err != nil {
		t.Fatal(err)
	}
	config := `{"version": 1, "env": {"GIT_AUTHOR_NAME": "Ada", "GIT_AUTHOR_EMAIL": "ada@example.com"}, "scripts": {
		"whoami": {"command": ["git", "var", "GIT_AUTHOR_IDENT"]},
		"broken": {"command": ["git", "no-such-command"], "timeout": "30s"}}}`
	if err := os.WriteFile(c.SharedPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err := execute("scripts", "1")
	if err != nil || !strings.Contains(out, "whoami  .    10m0s    git var GIT_AUTHOR_IDENT") ||
		!strings.Contains(out, "GIT_AUTHOR_NAME=Ada") || !strings.Contains(out, "Not trusted") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if _, _, err := execute("run", "1", "whoami"); err == nil || !strings.Contains(err.Error(), "narby scripts trust 1") {
		t.Fatalf("untrusted run: %v", err)
	}
	// The command to trust them is printed; run it as the user would.
	trust := strings.Fields(out[strings.LastIndex(out, "narby scripts trust"):])
	if out, _, err := execute(trust[1:]...); err != nil || !strings.HasPrefix(out, "Trusted repo 1's scripts") {
		t.Fatalf("trust %v: %v %q", trust, err, out)
	}

	out, _, err = execute("run", "1", "whoami")
	if err != nil || !strings.HasPrefix(out, "Ada <ada@example.com>") || !strings.Contains(out, "whoami passed in ") {
		t.Fatalf("run: %v\n%s", err, out)
	}
	out, _, err = execute("run", "1", "broken")
	if err == nil || err.Error() != "broken failed (exit 1)" || !strings.Contains(out, "no-such-command") {
		t.Fatalf("broken: %v\n%s", err, out)
	}
	out, _, err = execute("run", "1", "whoami", "--json")
	var run supervisor.ScriptRun
	if err != nil || json.Unmarshal([]byte(out), &run) != nil || run.State != "passed" || run.Task != 1 {
		t.Fatalf("json: %v %q", err, out)
	}
}
