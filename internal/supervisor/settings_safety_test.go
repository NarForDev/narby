package supervisor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/codex/codextest"
)

// TestCheckSettingsRefusesUnsafeNames: values reach command lines (cmd.exe
// on Windows for an npm shim), so every provider gets plain names only, even
// one that cannot list its models.
func TestCheckSettingsRefusesUnsafeNames(t *testing.T) {
	unlisted := listedProvider{err: errors.ErrUnsupported}
	for _, bad := range []agent.Settings{{Model: "x&whoami"}, {Effort: "low|calc"}, {Personality: "a\x1b]0;x\x07"}} {
		if err := checkSettings(context.Background(), unlisted, bad); errCode(err) != "bad_request" {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if err := checkSettings(context.Background(), agent.Claude(nil), agent.Settings{Model: "sonnet", Effort: "high"}); err != nil {
		t.Errorf("claude: %v", err)
	}
	for _, bad := range []agent.Settings{{Effort: "extreme"}, {Personality: "terse"}} {
		if err := checkSettings(context.Background(), agent.Claude(nil), bad); errCode(err) != "bad_request" {
			t.Errorf("claude %+v: %v", bad, err)
		}
	}
}

func TestClaudeSettingsAreCheckedWhenSet(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	for _, bad := range []agent.Settings{{Model: "x&whoami"}, {Effort: "extreme"}} {
		err := call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix", Provider: "claude", Settings: bad}, nil)
		if errCode(err) != "bad_request" {
			t.Errorf("create with %+v: %v", bad, err)
		}
	}
	err := call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix", Provider: "claude", Settings: agent.Settings{Personality: "terse"}}, nil)
	if errCode(err) != "not_found" {
		t.Errorf("create with a missing personality profile: %v", err)
	}
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix", Provider: "claude",
		Settings: agent.Settings{Model: " sonnet ", Effort: "high "}}, &task))
	if task.Settings == nil || task.Settings.Model != "sonnet" || task.Settings.Effort != "high" {
		t.Fatalf("create does not trim: %+v", task.Settings)
	}
	for _, bad := range []string{"x&whoami", "a b", "-x"} {
		if err := call(t, dir, "task.settings.set", settingsSetParams{Task: task.ID, Model: &bad}, nil); errCode(err) != "bad_request" {
			t.Errorf("set model %q: %v", bad, err)
		}
	}
	extreme := "extreme"
	if err := call(t, dir, "task.settings.set", settingsSetParams{Task: task.ID, Effort: &extreme}, nil); errCode(err) != "bad_request" ||
		!strings.Contains(err.Error(), "low, medium, high, xhigh, max") {
		t.Fatalf("set effort: %v", err)
	}
	var got TaskSettings
	must(t, call(t, dir, "task.settings", taskParams{Task: task.ID}, &got))
	if got.Model != "sonnet" || got.Effort != "high" {
		t.Fatalf("refused settings were stored: %+v", got)
	}
}

func TestLabelIsSanitized(t *testing.T) {
	got := TaskSettings{Provider: "codex", Settings: agent.Settings{Model: "gpt\x1b[2J\x1b]0;pwned\x07"}}.Label()
	if strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0x07) {
		t.Fatalf("label %q", got)
	}
}
