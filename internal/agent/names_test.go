package agent

import (
	"testing"

	"github.com/NarForDev/narby/internal/claude/claudetest"
)

func TestCheckNames(t *testing.T) {
	for _, ok := range []Settings{
		{},
		{Model: "gpt-6.1-sol", Effort: "xhigh"},
		{Model: "claude-sonnet-5", Effort: "max"},
		{Model: "opus[1m]"},
		{Model: "us.anthropic.claude-opus:0/v1", Effort: "ultra", Personality: "pragmatic"},
	} {
		if err := CheckNames(ok); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []Settings{
		{Model: "x&whoami"}, {Model: "a|b"}, {Model: "a b"}, {Model: "-flag"}, {Model: `x"y`}, {Model: "%PATH%"},
		{Model: "a^b"}, {Model: "a\x1b[31m"}, {Model: string(make([]byte, 201))},
		{Effort: "High"}, {Effort: "low&calc"}, {Effort: "-x"}, {Personality: "a b"},
	} {
		if err := CheckNames(bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

// TestClaudeRefusesUnsafeSettingsAtTurnStart: settings stored by an older
// narby, never checked, still cannot reach Claude Code's command line.
func TestClaudeRefusesUnsafeSettingsAtTurnStart(t *testing.T) {
	e := setupClaude(t, claudetest.Options{})
	for _, bad := range []Settings{{Model: "x&whoami"}, {Effort: "high&whoami"}} {
		must(t, e.m.SetSettings(e.task, bad))
		if outcome(t, e.turn(t, "hello", nil)) != "failed" {
			t.Errorf("%+v was not refused", bad)
		}
	}
	if runs := claudetest.ReadLog(t, e.log); len(runs) != 0 {
		t.Fatalf("claude ran: %q", runs)
	}
}
