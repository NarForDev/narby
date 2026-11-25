package cli

import (
	"strings"
	"testing"
)

func TestModelsAndTaskSettings(t *testing.T) {
	activeTask(t)
	out, _, err := execute("models")
	for _, want := range []string{"codex:\n", "gpt-fake (default)", "low medium* high", "gpt-fake-mini", "claude: cannot list its models"} {
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("models lacks %q: %v\n%s", want, err, out)
		}
	}
	if out, _, err := execute("models", "--provider", "codex", "--json"); err != nil || !strings.Contains(out, `"default_effort": "medium"`) || strings.Contains(out, "claude") {
		t.Fatalf("models --json: %v\n%s", err, out)
	}

	if out, _, err := execute("task", "show", "1"); err != nil || !strings.Contains(out, "Agent:     codex, its defaults\n") {
		t.Fatalf("show: %v\n%s", err, out)
	}
	if out, _, err := execute("task", "set", "1", "--model", "gpt-fake-mini"); err != nil || !strings.Contains(out, "codex, model gpt-fake-mini\n") {
		t.Fatalf("set model: %v\n%s", err, out)
	}
	if out, _, err := execute("task", "set", "1", "--effort", "low"); err != nil || !strings.Contains(out, "model gpt-fake-mini, effort low\n") {
		t.Fatalf("set effort keeps model: %v\n%s", err, out)
	}
	if out, _, err := execute("task", "set", "1", "--model", ""); err != nil || !strings.Contains(out, "codex, effort low\n") {
		t.Fatalf("reset model: %v\n%s", err, out)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"task", "set", "1"}, "nothing to change"},
		{[]string{"task", "set", "1", "--model", "gpt-9"}, "choose one of: gpt-fake, gpt-fake-mini"},
		{[]string{"task", "set", "1", "--personality", "friendly"}, `personality profile "friendly" not found`},
		{[]string{"task", "new", "1", "Other", "--effort", "ultra"}, "choose one of: low, medium, high"},
	} {
		if _, _, err := execute(c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
	if _, _, err := execute("task", "new", "1", "Other", "--provider", "claude", "--model", "sonnet", "--effort", "high"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute("task", "show", "2"); err != nil || !strings.Contains(out, "Agent:     claude, model sonnet, effort high\n") {
		t.Fatalf("show claude task: %v\n%s", err, out)
	}
}
