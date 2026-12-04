package tui

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// A frame is exactly width wide, keeps long text by wrapping it, and sets no
// background color, so a translucent terminal still shows through it.
func TestFrame(t *testing.T) {
	out := frame("short\n"+bold.Render(strings.Repeat("word ", 20)), 30)
	lines := strings.Split(out, "\n")
	for _, l := range lines {
		if w := ansi.StringWidth(l); w != 30 {
			t.Errorf("line %q is %d wide, want 30", ansi.Strip(l), w)
		}
	}
	if n := strings.Count(ansi.Strip(out), "word"); n != 20 {
		t.Errorf("frame kept %d of 20 words:\n%s", n, ansi.Strip(out))
	}
	if !strings.HasPrefix(ansi.Strip(lines[0]), "╭") || !strings.HasPrefix(ansi.Strip(lines[len(lines)-1]), "╰") {
		t.Errorf("frame is not closed:\n%s", ansi.Strip(out))
	}
	// SGR background parameters: 40–47, 100–107, and 48;… for 256/true color.
	if bg := regexp.MustCompile(`\x1b\[(?:[0-9;]*;)?(?:4[0-8]|10[0-7])(?:[;m])`); bg.MatchString(out) {
		t.Errorf("frame sets a background color: %q", out)
	}
}

// A chat's replies take its provider's color: the one its turns ran with,
// or, before a turn names it, the one its next turn uses. Other lines, and
// providers without a color, stay as they were.
// Diff lines in command output and approvals are green when added and red
// when removed; file headers and other lines stay plain.
func TestDiffLinesAreColored(t *testing.T) {
	for _, tc := range []struct {
		text string
		want lipgloss.Style
	}{
		{"│ +print('hi')", green},
		{"│ -print('bye')", red},
		{"  │ +added in an approval", green},
		{"  │ -removed in an approval", red},
		{"│ +++ b/greet.py", lipgloss.NewStyle()},
		{"│ --- a/greet.py", lipgloss.NewStyle()},
		{"│  unchanged", lipgloss.NewStyle()},
		{"- not command output", lipgloss.NewStyle()},
	} {
		lines := []transcript.Line{{Kind: transcript.Plain, Text: tc.text}}
		if got, want := render(lines, 80, lipgloss.NewStyle()), tc.want.Render(tc.text); got != want {
			t.Errorf("%q: %q, want %q", tc.text, got, want)
		}
	}
	// Only plain lines: an agent's reply starting with "│ -" keeps its color.
	reply := []transcript.Line{{Kind: transcript.Reply, Text: "│ -x", Provider: "codex"}}
	if got, want := render(reply, 80, lipgloss.NewStyle()), providerStyle["codex"].Render("│ -x"); got != want {
		t.Errorf("reply: %q, want %q", got, want)
	}
}

func TestReplyColorFollowsTheProvider(t *testing.T) {
	c := newChat(1)
	reply := []transcript.Line{{Kind: transcript.Reply, Text: "Done."}, {Kind: transcript.Bad, Text: "✗ no"}}
	if got, want := render(reply, 40, c.replyStyle()), "Done.\n"+red.Render("✗ no"); got != want {
		t.Errorf("no provider yet: %q, want %q", got, want)
	}
	c.settings = &supervisor.TaskSettings{Provider: "codex"}
	if got, want := render(reply[:1], 40, c.replyStyle()), providerStyle["codex"].Render("Done."); got != want {
		t.Errorf("codex: %q, want %q", got, want)
	}
	data, _ := json.Marshal(map[string]string{"prompt": "hi", "provider": "claude"})
	c.event(store.Event{Seq: 1, Type: "turn.started", Data: data})
	if got, want := render(reply[:1], 40, c.replyStyle()), providerStyle["claude"].Render("Done."); got != want {
		t.Errorf("claude, from turn.started: %q, want %q", got, want)
	}
	if !strings.HasPrefix(c.status(&app{}, supervisor.TaskView{}, 80), providerStyle["codex"].Render("codex")) {
		t.Errorf("status line does not lead with the colored provider: %q", c.status(&app{}, supervisor.TaskView{}, 80))
	}
	// A reply keeps the color of the provider that wrote it, as after /switch.
	old := []transcript.Line{{Kind: transcript.Reply, Text: "Earlier.", Provider: "codex"}}
	if got, want := render(old, 40, c.replyStyle()), providerStyle["codex"].Render("Earlier."); got != want {
		t.Errorf("an earlier provider's reply: %q, want %q", got, want)
	}
	c.provider, c.settings = "", &supervisor.TaskSettings{Provider: "fake"}
	if got := render(reply[:1], 40, c.replyStyle()); got != "Done." {
		t.Errorf("a provider without a color: %q", got)
	}
}
