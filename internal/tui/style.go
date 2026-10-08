package tui

import (
	"charm.land/lipgloss/v2"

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
