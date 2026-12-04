package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
)

func TestCodexLoginWithAPIKeyHandsTheKeyToCodex(t *testing.T) {
	const key = "sk-FAKE-TEST-KEY-not-real-0000"
	state := filepath.Join(t.TempDir(), "state")
	serveWithCodex(t, codextest.Options{StateFile: state})

	out, err := executeWithInput(key+"\n", "codex", "login", "--with-api-key")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"input is not hidden here", "signed in with an API key", "billed to that OpenAI API key"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, key) || strings.Contains(out, "Usage limit") {
		t.Fatalf("output: %q", out)
	}
	// Codex, not Narby, holds the key.
	if data, _ := os.ReadFile(state); string(data) != "apikey:"+key {
		t.Fatalf("codex state %q", data)
	}
	if out, _, err := execute("codex", "status"); err != nil || !strings.Contains(out, "signed in with an API key") {
		t.Fatalf("status: %v %q", err, out)
	}

	if _, err := executeWithInput("  \n", "codex", "login", "--with-api-key"); err == nil || !strings.Contains(err.Error(), "no API key") {
		t.Fatalf("empty key: %v", err)
	}
	if _, err := executeWithInput(key, "codex", "login", "--with-api-key", "--device-code"); err == nil || strings.Contains(err.Error(), key) {
		t.Fatalf("with --device-code: %v", err)
	}
}

func TestCodexStatusShowsUsageLimits(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(state, []byte("signed-in"), 0o600); err != nil {
		t.Fatal(err)
	}
	serveWithCodex(t, codextest.Options{StateFile: state})
	out, _, err := execute("codex", "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"signed in with ChatGPT (plus)", "Usage limit codex: 42% of 5h used, resets ", "; 7% of 7d used, resets "} {
		if !strings.Contains(out, want) {
			t.Fatalf("status lacks %q:\n%s", want, out)
		}
	}
}

func TestUnnamedUsageLimitIsCalledCodex(t *testing.T) {
	var b strings.Builder
	err := printCodexStatus(&b, supervisor.CodexStatus{Version: "1", SignedIn: true, Account: &supervisor.CodexAccount{Type: "chatgpt"},
		RateLimits: []supervisor.CodexRateLimit{{Windows: []supervisor.CodexLimitWindow{{UsedPercent: 42}}}}})
	if err != nil || !strings.Contains(b.String(), "Usage limit Codex: 42% used\n") {
		t.Fatalf("%v %q", err, b.String())
	}
}

func TestUsageSummarizesTurns(t *testing.T) {
	activeTask(t)
	out, _, err := execute("chat", "1", "hello")
	if err != nil || !strings.Contains(out, "150 tokens in (30 cached), 15 out") {
		t.Fatalf("chat: %v\n%s", err, out)
	}
	if _, _, err := execute("chat", "1", "hello again"); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute("usage", "1", "--json")
	var rows []store.UsageSummary
	if err != nil || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 {
		t.Fatalf("usage --json: %v %q", err, out)
	}
	if r := rows[0]; r.Provider != "codex" || r.Auth != "" || r.Turns != 2 || r.InputTokens != 300 || r.CachedInputTokens != 60 || r.OutputTokens != 30 || r.SessionCostUSD != nil {
		t.Fatalf("summary: %+v", r)
	}
	out, _, err = execute("usage")
	if err != nil || !strings.Contains(out, "1 Fix login") || !strings.Contains(out, "not reported") {
		t.Fatalf("usage: %v\n%s", err, out)
	}
	if _, _, err := execute("usage", "99"); err == nil {
		t.Fatal("usage of a missing task")
	}
}

func TestClaudeStatusSaysAKeyIsSetWithoutShowingIt(t *testing.T) {
	const key = "sk-ant-FAKE-TEST-KEY-not-real"
	for _, name := range []string{"ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		t.Setenv(name, "")
	}
	t.Setenv("ANTHROPIC_API_KEY", key) // read by the in-process supervisor
	serveWithCodex(t, codextest.Options{})
	out, _, err := execute("claude", "status")
	if err != nil || !strings.Contains(out, "billed to that API key, not your subscription") || !strings.Contains(out, "does not check") {
		t.Fatalf("status: %v %q", err, out)
	}
	asJSON, _, err := execute("claude", "status", "--json")
	if err != nil || !strings.Contains(asJSON, `"anthropic_api_key_set": true`) {
		t.Fatalf("status --json: %v %q", err, asJSON)
	}
	if strings.Contains(out+asJSON, key) || strings.Contains(out+asJSON, "sk-ant") {
		t.Fatal("the key was shown")
	}

	t.Setenv("ANTHROPIC_API_KEY", "")
	if out, _, _ := execute("claude", "status"); !strings.Contains(out, "is not set: Claude Code turns use your Claude Code login") {
		t.Fatalf("unset: %q", out)
	}
}
