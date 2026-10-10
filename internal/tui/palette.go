package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/suki/internal/transcript"
)

// palette is a searchable list of actions and commands, opened with Ctrl+P
// over the current screen. Actions run at once; a command is put in the
// screen's input, since most need arguments.
type palette struct {
	input  textinput.Model
	cursor int
	under  screen // the screen it opened over, which shows command output
}

// entry is one palette item. Every action is also a "/" command.
type entry struct {
	label  string // what the fuzzy match runs against
	desc   string
	line   string // the "/" command line
	action bool   // run line at once, rather than fill the input with it
}

// prefiller is a screen whose input a palette command can fill.
type prefiller interface {
	prefill(text string) tea.Cmd
}

func newPalette(under screen) *palette {
	in := textinput.New()
	in.Prompt = "> "
	in.Placeholder = "search actions and commands"
	in.Focus()
	return &palette{input: in, under: under}
}

// output passes on what a "/" command run before the palette opened prints.
func (p *palette) output(line transcript.Line) { p.under.output(line) }

// entries are the TUI's own actions, the open tasks, then the CLI commands.
func (p *palette) entries(a *app) []entry {
	es := []entry{
		{"Home", "the task list", "/home", true},
		{"Attention", "what needs you", "/attention", true},
		{"Quit", "leave Suki; agents keep running", "/quit", true},
	}
	for _, t := range a.tasks {
		if t.State != "done" {
			es = append(es, entry{fmt.Sprintf("Open #%d %s", t.ID, transcript.Clean(t.Title)), t.ProjectName, fmt.Sprintf("/chat %d", t.ID), true})
		}
	}
	for _, c := range a.opts.Commands {
		if _, refused := unavailable[c.Path]; refused {
			continue
		}
		es = append(es, entry{"/" + c.Path, c.Short, "/" + c.Path + " ", false})
	}
	return es
}

// matches are the entries matching the query, best first; ties keep order.
func (p *palette) matches(a *app) []entry {
	type scored struct {
		e     entry
		score int
	}
	var ms []scored
	query := strings.TrimSpace(p.input.Value())
	for _, e := range p.entries(a) {
		if score, ok := fuzzy(query, e.label); ok {
			ms = append(ms, scored{e, score})
		}
	}
	slices.SortStableFunc(ms, func(x, y scored) int { return y.score - x.score })
	out := make([]entry, len(ms))
	for i, m := range ms {
		out[i] = m.e
	}
	return out
}

func (p *palette) update(a *app, msg tea.Msg) tea.Cmd {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	ms := p.matches(a)
	switch key.String() {
	case "esc", "ctrl+p":
		a.pop()
		return nil
	case "up", "ctrl+k":
		p.cursor = max(p.cursor-1, 0)
		return nil
	case "down", "ctrl+j":
		p.cursor = max(min(p.cursor+1, len(ms)-1), 0)
		return nil
	case "enter":
		if p.cursor >= len(ms) {
			return nil
		}
		e := ms[p.cursor]
		a.pop()
		if s, ok := a.top().(prefiller); ok && !e.action {
			return s.prefill(e.line)
		}
		return a.command(strings.TrimSpace(e.line), a.openTask())
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	p.cursor = 0
	return cmd
}

func (p *palette) view(a *app, width, height int) string {
	var b strings.Builder
	b.WriteString(bold.Render("Command palette") + "\n" + p.input.View() + "\n\n")
	ms := p.matches(a)
	if len(ms) == 0 {
		b.WriteString(faint.Render("No match.") + "\n")
	}
	rows := max(height-6, 1)
	first := max(p.cursor-rows+1, 0)
	for i := first; i < len(ms) && i < first+rows; i++ {
		cursor := "  "
		if i == p.cursor {
			cursor = "▸ "
		}
		line := cursor + ms[i].label
		if ms[i].desc != "" {
			line += "  " + faint.Render(transcript.Clean(ms[i].desc))
		}
		if i == p.cursor {
			line = bold.Render(line)
		}
		b.WriteString(ansi.Truncate(line, width, "…") + "\n")
	}
	b.WriteString("\n" + faint.Render("↑↓ move · Enter run, or fill the input for a command · Esc close"))
	return b.String()
}

// fuzzy reports whether query's characters appear in text in order, case
// insensitively, and scores the match: consecutive characters and ones at
// the start of a word score higher. An empty query matches everything.
func fuzzy(query, text string) (int, bool) {
	q := []rune(strings.ToLower(query))
	t := []rune(strings.ToLower(text))
	score, qi, prev := 0, 0, -2
	for ti := 0; ti < len(t) && qi < len(q); ti++ {
		if t[ti] != q[qi] {
			continue
		}
		score++
		if ti == prev+1 {
			score += 2
		}
		if ti == 0 || !unicode.IsLetter(t[ti-1]) && !unicode.IsDigit(t[ti-1]) {
			score += 3
		}
		prev = ti
		qi++
	}
	return score, qi == len(q)
}

// commandSuggestions completes "/" in a chat: the TUI's own commands, then
// every CLI command.
func commandSuggestions(cmds []Command) []string {
	s := []string{"/home", "/attention", "/help", "/quit", "/model", "/effort"}
	for _, c := range cmds {
		s = append(s, "/"+c.Path)
	}
	return s
}
