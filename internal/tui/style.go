package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/narby/internal/transcript"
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

// providerStyle colors each provider's replies, and its name in the status
// line, with colors that mean nothing else here: green, red and yellow
// stay success, failure and attention. Other providers' replies are plain.
var providerStyle = map[string]lipgloss.Style{
	"claude": lipgloss.NewStyle().Foreground(lipgloss.Magenta),
	"codex":  lipgloss.NewStyle().Foreground(lipgloss.Cyan),
	"ollama": lipgloss.NewStyle().Foreground(lipgloss.Blue),
}

var kindStyle = map[transcript.Kind]lipgloss.Style{
	transcript.Plain:     lipgloss.NewStyle(),
	transcript.Prompt:    bold,
	transcript.Good:      green,
	transcript.Bad:       red,
	transcript.Warn:      yellow,
	transcript.Reasoning: faint,
}

// diffStyle colors a diff line shown in the transcript, as command output
// ("│ +x") or in an approval ("  │ -x"): additions green, removals red.
// File headers (+++, ---) and other lines keep style.
func diffStyle(text string, style lipgloss.Style) lipgloss.Style {
	body, ok := strings.CutPrefix(strings.TrimLeft(text, " "), "│ ")
	switch {
	case !ok || strings.HasPrefix(body, "+++") || strings.HasPrefix(body, "---"):
		return style
	case strings.HasPrefix(body, "+"):
		return green
	case strings.HasPrefix(body, "-"):
		return red
	}
	return style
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
