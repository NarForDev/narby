package tui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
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
