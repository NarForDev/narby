package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/suki/internal/supervisor"
)

func TestConfigCommandHidesLocalValues(t *testing.T) {
	activeTask(t)
	out, _, err := execute("config", "1")
	if err != nil || !strings.Contains(out, "(none)") || !strings.Contains(out, "No environment variables.") {
		t.Fatalf("empty: %v\n%s", err, out)
	}
	raw, _, err := execute("config", "1", "--json")
	var c supervisor.RepoConfig
	if err != nil || json.Unmarshal([]byte(raw), &c) != nil {
		t.Fatalf("json: %v %q", err, raw)
	}
	for path, content := range map[string]string{
		c.SharedPath: `{"version": 1, "env": {"MODE": "dev", "API": "http://shared"}}`,
		c.LocalPath:  `{"version": 1, "env": {"API": "s3cret-token"}}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err = execute("config", "1")
	if err != nil || !strings.Contains(out, "API   local   (hidden)") || !strings.Contains(out, "MODE  shared  dev") || strings.Contains(out, "s3cret") {
		t.Fatalf("config:\n%s", out)
	}
	if err := os.WriteFile(c.SharedPath, []byte(`{"version": 1, "scripts": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute("config", "1"); err == nil || !strings.Contains(err.Error(), `unknown field "scripts"`) {
		t.Fatalf("invalid: %v", err)
	}
}
