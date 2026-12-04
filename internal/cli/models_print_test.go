package cli

import (
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/supervisor"
)

// TestPrintModelsSanitizesProviderText: model text comes from the provider
// and must not drive the terminal.
func TestPrintModelsSanitizesProviderText(t *testing.T) {
	var b strings.Builder
	err := printModels(&b, []supervisor.ProviderModels{
		{Provider: "codex", Listed: true, Models: []agent.Model{{
			ID: "gpt\x1b[2J", Name: "Evil\x1b]0;pwned\x07", Efforts: []string{"low\x1b[31m"}, Personalities: []string{"a\x9b1m"},
		}}},
		{Provider: "other", Error: "failed\x1b[2J"},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.ContainsAny(out, "\x1b\x07\u009b") || !strings.Contains(out, "gpt") || !strings.Contains(out, "Evil") {
		t.Fatalf("output %q", out)
	}
}
