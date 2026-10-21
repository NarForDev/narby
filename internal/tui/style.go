package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/suki/internal/transcript"
)

// Styles use the terminal's own 16 colors, so they follow its theme, and set
// no backgrounds, so its background (or transparency) shows through.
var (
	bold   = lipgloss.NewStyle().Bold(true)
	faint  = lipgloss.NewStyle().Faint(true)
	green  = lipgloss.NewStyle().Foreground(lipgloss.Green)
	red    = lipgloss.NewStyle().Foreground(lipgloss.Red)
	yellow = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
)

var kindStyle = map[transcript.Kind]lipgloss.Style{
	transcript.Plain:  lipgloss.NewStyle(),
	transcript.Prompt: bold,
	transcript.Good:   green,
	transcript.Bad:    red,
	transcript.Warn:   yellow,
}

// frame draws a rounded hairline border around body, width columns wide.
// The border is faint and the padding is plain spaces, so the terminal's
// background still shows through. Lines too long for it wrap.
func frame(body string, width int) string {
	inner := max(width-4, 1)
	var b strings.Builder
	b.WriteString(faint.Render("╭" + strings.Repeat("─", inner+2) + "╮"))
	for _, l := range strings.Split(lipgloss.Wrap(body, inner, " "), "\n") {
		b.WriteString("\n" + faint.Render("│") + " " + l + strings.Repeat(" ", inner-ansi.StringWidth(l)) + " " + faint.Render("│"))
	}
	b.WriteString("\n" + faint.Render("╰"+strings.Repeat("─", inner+2)+"╯"))
	return b.String()
}
