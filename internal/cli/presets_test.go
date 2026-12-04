package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPresetCommands(t *testing.T) {
	activeTask(t) // task 1 works with codex
	run := func(args ...string) string {
		t.Helper()
		out, _, err := execute(args...)
		if err != nil {
			t.Fatalf("narby %v: %v", args, err)
		}
		return out
	}
	if out := run("preset", "list"); !strings.HasPrefix(out, "No presets.") {
		t.Fatalf("empty list: %q", out)
	}
	if out := run("preset", "add", "deep", "--provider", "codex", "--model", "gpt-fake-mini", "--effort", "medium", "--description", "hard bugs"); out != "Saved preset deep\n" {
		t.Fatalf("add: %q", out)
	}
	run("preset", "add", "careful", "--provider", "claude")
	if _, _, err := execute("preset", "add", "x"); err == nil || !strings.Contains(err.Error(), "provider") {
		t.Fatalf("add without provider: %v", err)
	}
	if _, _, err := execute("preset", "add", "deep", "--provider", "codex"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate: %v", err)
	}
	if _, _, err := execute("preset", "add", "x", "--provider", "codex", "--model", "gpt-fake-mini", "--effort", "high"); err == nil || !strings.Contains(err.Error(), "choose one of: low, medium") {
		t.Fatalf("effort the model lacks: %v", err)
	}
	if out := run("preset", "list"); !strings.Contains(out, "deep     codex     gpt-fake-mini  medium") || !strings.Contains(out, "careful  claude    default") {
		t.Fatalf("list:\n%s", out)
	}
	if out := run("preset", "show", "deep"); !strings.Contains(out, "Effort:       medium\n") || !strings.Contains(out, "Description:  hard bugs\n") {
		t.Fatalf("show:\n%s", out)
	}

	if out := run("preset", "apply", "deep", "1"); out != "Task 1 uses preset deep from its next turn\n" {
		t.Fatalf("apply: %q", out)
	}
	if out := run("task", "show", "1"); !strings.Contains(out, "codex, model gpt-fake-mini, effort medium") {
		t.Fatalf("settings after apply: %q", out)
	}
	if out := run("chat", "1", "hello"); !strings.Contains(out, "turn completed") {
		t.Fatalf("turn with the preset's settings:\n%s", out)
	}
	if _, _, err := execute("preset", "apply", "careful", "1"); err == nil || !strings.Contains(err.Error(), "keeps its agent") {
		t.Fatalf("apply for another agent: %v", err)
	}
	if out := run("task", "new", "1", "Review", "--preset", "careful"); !strings.HasPrefix(out, "Created task 2") {
		t.Fatalf("task new with preset: %q", out)
	}
	if _, _, err := execute("task", "new", "1", "X", "--preset", "careful", "--provider", "codex"); err == nil || !strings.Contains(err.Error(), "is for claude") {
		t.Fatalf("preset and another provider: %v", err)
	}
	if _, _, err := execute("task", "new", "1", "X", "--preset", "deep", "--effort", "low"); err == nil || !strings.Contains(err.Error(), "--preset sets") {
		t.Fatalf("preset and explicit settings: %v", err)
	}

	// Export, then import into a clean slate: all or nothing.
	file := filepath.Join(t.TempDir(), "presets.json")
	if out := run("preset", "export", "-o", file); out != "Exported 2 preset(s) to "+file+"\n" {
		t.Fatalf("export: %q", out)
	}
	data, err := os.ReadFile(file)
	if err != nil || !strings.HasPrefix(string(data), "{\n  \"version\": 1,\n") {
		t.Fatalf("exported file: %v\n%s", err, data)
	}
	if out := run("preset", "export", "careful"); !strings.Contains(out, `"name": "careful"`) || strings.Contains(out, "deep") {
		t.Fatalf("export one to stdout:\n%s", out)
	}
	if _, _, err := execute("preset", "import", file); err == nil || !strings.Contains(err.Error(), "nothing was imported") {
		t.Fatalf("import over existing presets: %v", err)
	}
	run("preset", "rm", "deep")
	if out := run("preset", "import", file, "--replace"); out != "Imported 2 preset(s): careful, deep\n" {
		t.Fatalf("import: %q", out)
	}
	out, err := executeWithInput(`{"version": 1, "presets": [{"name": "n", "provider": "codex", "api_key": "x"}]}`, "preset", "import", "-")
	if err == nil || !strings.Contains(err.Error(), `unknown field "api_key"`) {
		t.Fatalf("import with an unexpected field: %v %q", err, out)
	}
	if out := run("preset", "rm", "careful"); out != "Removed preset careful\n" {
		t.Fatalf("rm: %q", out)
	}
	if _, _, err := execute("preset", "show", "careful"); err == nil {
		t.Fatal("shown after removal")
	}
}
