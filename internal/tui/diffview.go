package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/suki/internal/git"
	"github.com/NarForDev/suki/internal/supervisor"
	"github.com/NarForDev/suki/internal/transcript"
)

// diffView is the review screen for one task, over its tab: the files it
// changed with their review state, and the selected file's patch. Marking a
// file reviewed, commenting on a line and sending the comments to the agent
// each take their own key; the rest only reads.
type diffView struct {
	task        int64
	uncommitted bool // the worktree against HEAD, rather than since the base

	loaded  bool
	diff    supervisor.TaskDiff
	files   []diffFile
	unsent  int  // comments not yet sent to the agent
	running bool // the task's turn, as last seen; its end reloads

	file    int  // the selected file
	inPatch bool // the keys move in the patch, not the file list
	line    int  // the selected patch line
	top     int  // the first patch line shown

	mode  string // "", "comment" (typing one) or "send" (confirming)
	input textinput.Model
	note  transcript.Line
}

// diffFile is a changed file: its counts, review state and patch.
type diffFile struct {
	git.FileStat
	state string // "reviewed", "changed" since then, or "unreviewed"
	patch patchFile
}

// diffLoadedMsg is what a load read for view.
type diffLoadedMsg struct {
	view     *diffView
	diff     supervisor.TaskDiff
	review   supervisor.ReviewStatus
	comments []supervisor.CommentView
	err      error
}

// diffDoneMsg reports a change made from view; it reloads.
type diffDoneMsg struct {
	view *diffView
	note transcript.Line
}

func newDiffView(task int64) *diffView {
	in := textinput.New()
	in.Prompt = "> "
	in.Placeholder = "comment for the agent"
	return &diffView{task: task, input: in}
}

// openReview shows the review screen for the tab's task.
func (a *app) openReview(task int64, out func(transcript.Line)) tea.Cmd {
	if task == 0 {
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ open a task's tab to review its changes"})
		return nil
	}
	v := newDiffView(task)
	if t, ok := a.task(task); ok {
		v.running = t.Running
	}
	return a.push(v, v.load(a))
}

func (v *diffView) output(l transcript.Line) { v.note = l }

// load reads the diff, the review state and the unsent comments.
func (v *diffView) load(a *app) tea.Cmd {
	return func() tea.Msg {
		m := diffLoadedMsg{view: v}
		m.err = a.c.call("task.diff", map[string]any{"id": v.task, "worktree": v.uncommitted}, &m.diff)
		if m.err == nil {
			m.err = a.c.call("review.status", map[string]int64{"task": v.task}, &m.review)
		}
		if m.err == nil {
			m.err = a.c.call("comment.list", map[string]any{"task": v.task, "pending": true}, &m.comments)
		}
		return m
	}
}

// change runs a mutating call, then reports note, or the error.
func (v *diffView) change(a *app, method string, params any, note func(out any) string, out any) tea.Cmd {
	return func() tea.Msg {
		if err := a.c.call(method, params, out); err != nil {
			return diffDoneMsg{v, transcript.Line{Kind: transcript.Bad, Text: "✗ " + err.Error()}}
		}
		return diffDoneMsg{v, transcript.Line{Kind: transcript.Good, Text: note(out)}}
	}
}

// take takes a load's result, keeping the selected file and line.
func (v *diffView) take(m diffLoadedMsg) {
	if m.err != nil {
		v.note = transcript.Line{Kind: transcript.Bad, Text: "✗ " + m.err.Error()}
		return
	}
	selected := ""
	if f := v.current(); f != nil {
		selected = f.Path
	}
	states := map[string]string{}
	for _, f := range m.review.Files {
		states[f.Path] = f.State
	}
	patches := map[string]patchFile{}
	for _, p := range parsePatch(m.diff.Patch) {
		patches[p.path] = p
	}
	v.diff, v.loaded, v.unsent, v.files = m.diff, true, len(m.comments), nil
	for _, s := range m.diff.Files {
		state := states[s.Path]
		if state == "" {
			state = "unreviewed"
		}
		v.files = append(v.files, diffFile{FileStat: s, state: state, patch: patches[s.Path]})
	}
	v.file = 0
	for i, f := range v.files {
		if f.Path == selected {
			v.file = i
		}
	}
	if f := v.current(); f == nil || f.Path != selected {
		v.line, v.top = 0, 0
	} else {
		v.line = min(v.line, max(len(f.patch.lines)-1, 0))
	}
}

func (v *diffView) current() *diffFile {
	if v.file < len(v.files) {
		return &v.files[v.file]
	}
	return nil
}

func (v *diffView) update(a *app, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case diffLoadedMsg:
		if msg.view == v {
			v.take(msg)
		}
	case diffDoneMsg:
		if msg.view == v {
			v.note = msg.note
			return v.load(a)
		}
	case refreshMsg:
		// The agent may have changed files: reload when its turn ends.
		t, ok := a.task(v.task)
		ended := ok && v.running && !t.Running
		v.running = ok && t.Running
		if ended {
			return v.load(a)
		}
	case tea.KeyPressMsg:
		return v.key(a, msg)
	}
	return nil
}

func (v *diffView) key(a *app, msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	switch v.mode {
	case "comment":
		switch key {
		case "esc":
			v.mode = ""
			v.input.Reset()
			return nil
		case "enter":
			body := strings.TrimSpace(v.input.Value())
			v.mode = ""
			v.input.Reset()
			if body == "" {
				return nil
			}
			return v.comment(a, body)
		}
		var cmd tea.Cmd
		v.input, cmd = v.input.Update(msg)
		return cmd
	case "send":
		v.mode = ""
		if key != "y" {
			return nil
		}
		return v.change(a, "comment.send", map[string]int64{"task": v.task}, func(out any) string {
			n := len(out.(*supervisor.CommentsSent).Sent)
			return fmt.Sprintf("Sent %d %s to the agent.", n, plural(n, "comment"))
		}, &supervisor.CommentsSent{})
	}
	f := v.current()
	switch key {
	case "esc", "q":
		a.pop()
	case "tab":
		v.inPatch = !v.inPatch && f != nil && len(f.patch.lines) > 0
	case "up", "k":
		if v.inPatch {
			v.line = max(v.line-1, 0)
		} else {
			v.selectFile(v.file - 1)
		}
	case "down", "j":
		if v.inPatch {
			v.line = min(v.line+1, max(len(f.patch.lines)-1, 0))
		} else {
			v.selectFile(v.file + 1)
		}
	case "pgup", "pgdown":
		if f != nil {
			step := max(a.height/2, 1)
			if key == "pgup" {
				step = -step
			}
			v.inPatch = len(f.patch.lines) > 0
			v.line = max(min(v.line+step, len(f.patch.lines)-1), 0)
		}
	case "]":
		v.selectFile(v.file + 1)
	case "[":
		v.selectFile(v.file - 1)
	case "n", "p":
		if f != nil {
			v.inPatch = len(f.patch.lines) > 0
			v.line = nextHunk(f.patch.lines, v.line, key == "n")
		}
	case "m":
		if f != nil {
			path := f.Path
			return v.change(a, "review.mark", map[string]any{"task": v.task, "paths": []string{path}}, func(any) string {
				return "Marked " + transcript.Clean(path) + " reviewed."
			}, nil)
		}
	case "c":
		if _, _, ok := v.target(); !ok {
			v.note = transcript.Line{Kind: transcript.Warn, Text: "Tab into the patch and pick a line to comment on."}
			return nil
		}
		v.mode = "comment"
		return v.input.Focus()
	case "s":
		if v.unsent == 0 {
			v.note = transcript.Line{Kind: transcript.Warn, Text: "No comments to send: c comments on a line."}
			return nil
		}
		v.mode = "send"
	case "w":
		v.uncommitted = !v.uncommitted
		v.file, v.line, v.top = 0, 0, 0
		return v.load(a)
	case "r":
		return v.load(a)
	}
	return nil
}

func (v *diffView) selectFile(i int) {
	if i < 0 || i >= len(v.files) || i == v.file {
		return
	}
	v.file, v.line, v.top = i, 0, 0
	v.inPatch = v.inPatch && len(v.files[i].patch.lines) > 0
}

// nextHunk is the next (or previous) hunk header from line, or line.
func nextHunk(lines []patchLine, line int, forward bool) int {
	for i := line; ; {
		if forward {
			i++
		} else {
			i--
		}
		if i < 0 || i >= len(lines) {
			return line
		}
		if lines[i].kind == '@' {
			return i
		}
	}
}

// target is the line a comment would be on: an added or unchanged line in
// the worktree, or a removed line in the commit the diff is from.
func (v *diffView) target() (line int, rev string, ok bool) {
	f := v.current()
	if f == nil || !v.inPatch || v.line >= len(f.patch.lines) {
		return 0, "", false
	}
	switch l := f.patch.lines[v.line]; l.kind {
	case '+', ' ':
		return l.new, "", true
	case '-':
		return l.old, v.diff.From, true
	}
	return 0, "", false
}

func (v *diffView) comment(a *app, body string) tea.Cmd {
	line, rev, ok := v.target()
	if !ok {
		return nil
	}
	path := v.current().Path
	return v.change(a, "comment.add", map[string]any{"task": v.task, "path": path, "line_start": line, "rev": rev, "body": body}, func(any) string {
		return fmt.Sprintf("Commented on %s:%d; s sends your comments to the agent.", transcript.Clean(path), line)
	}, nil)
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// reviewMark is a file's review state as a mark.
var reviewMark = map[string]string{"reviewed": green.Render("✓"), "changed": yellow.Render("~"), "unreviewed": "•"}

func (v *diffView) view(a *app, width, height int) string {
	t, _ := a.task(v.task)
	scope := "since the task started"
	if v.uncommitted {
		scope = "uncommitted"
	}
	added, deleted := 0, 0
	for _, f := range v.files {
		added, deleted = added+f.Added, deleted+f.Deleted
	}
	header := bold.Render(transcript.Clean(t.Title)) + faint.Render(fmt.Sprintf(" · changes %s · %d %s, +%d −%d", scope, len(v.files), plural(len(v.files), "file"), added, deleted))
	if v.unsent > 0 {
		header += yellow.Render(fmt.Sprintf(" · %d %s unsent", v.unsent, plural(v.unsent, "comment")))
	}

	var footer []string
	if v.note.Text != "" {
		footer = append(footer, kindStyle[v.note.Kind].Render(ansi.Truncate(v.note.Text, width, "…")))
	}
	if v.diff.Truncated {
		footer = append(footer, yellow.Render("The patch was cut at git's output limit; suki diff --stat lists every file."))
	}
	switch v.mode {
	case "comment":
		line, _, _ := v.target()
		footer = append(footer, faint.Render(fmt.Sprintf("Comment on %s:%d · Enter add · Esc cancel", transcript.Clean(v.current().Path), line)), v.input.View())
	case "send":
		footer = append(footer, yellow.Render(fmt.Sprintf("Send %d %s to the agent? It starts a turn, or waits for the running one. [y/N]", v.unsent, plural(v.unsent, "comment"))))
	}
	hints := "↑↓ file · Tab patch · ]/[ file · m mark reviewed · w uncommitted · r reload · Esc close"
	if v.inPatch {
		hints = "↑↓ line · n/p hunk · c comment · s send · m mark reviewed · Tab files · Esc close"
	}
	footer = append(footer, faint.Render(ansi.Truncate(hints, width, "…")))

	rows := max(height-1-len(footer), 4)
	var body string
	switch {
	case !v.loaded:
		body = faint.Render("Reading the changes…")
	case len(v.files) == 0:
		body = faint.Render("No changes " + scope + ".")
	case width >= 100: // side by side
		lw := min(40, width/3)
		body = lipgloss.JoinHorizontal(lipgloss.Top, frame(v.list(lw-4, rows-2), lw), frame(v.patch(width-lw-4, rows-2), width-lw))
	default: // the list above the patch
		lr := min(len(v.files), max(rows/3-2, 1))
		body = frame(v.list(width-4, lr), width) + "\n" + frame(v.patch(width-4, max(rows-lr-4, 1)), width)
	}
	return ansi.Truncate(header, width, "…") + "\n" + body + "\n" + strings.Join(footer, "\n")
}

// list is the file list, rows lines of width cells, scrolled to the
// selected file.
func (v *diffView) list(width, rows int) string {
	first := max(min(v.file-rows/2, len(v.files)-rows), 0)
	var out []string
	for i := first; i < len(v.files) && len(out) < rows; i++ {
		f := v.files[i]
		cursor := "  "
		path := transcript.Clean(f.Path)
		if i == v.file {
			cursor = "▸ "
			if !v.inPatch {
				path = bold.Render(path)
			}
		}
		counts := faint.Render(fmt.Sprintf("  +%d −%d", f.Added, f.Deleted))
		if f.Binary {
			counts = faint.Render("  binary")
		}
		out = append(out, ansi.Truncate(cursor+reviewMark[f.state]+" "+path+counts, width, "…"))
	}
	return pad(out, rows)
}

// patch is the selected file's patch, rows lines of width cells, scrolled
// to keep the selected line in view.
func (v *diffView) patch(width, rows int) string {
	f := v.current()
	switch {
	case f == nil:
		return pad(nil, rows)
	case f.Binary || f.patch.binary:
		return pad([]string{faint.Render("Binary file; its content is not shown.")}, rows)
	case len(f.patch.lines) == 0:
		return pad([]string{faint.Render("No lines to show.")}, rows)
	}
	if v.line < v.top {
		v.top = v.line
	}
	if v.line >= v.top+rows {
		v.top = v.line - rows + 1
	}
	var out []string
	for i := v.top; i < len(f.patch.lines) && len(out) < rows; i++ {
		l := f.patch.lines[i]
		cursor := " "
		if v.inPatch && i == v.line {
			cursor = bold.Render("▸")
		}
		text := transcript.Clean(strings.ReplaceAll(l.text, "\t", "    "))
		var line string
		switch l.kind {
		case '@':
			line = faint.Render(text)
		case '\\':
			line = faint.Render("   " + text)
		default:
			gutter := faint.Render(fmt.Sprintf("%4s %4s ", number(l.old), number(l.new)))
			switch l.kind {
			case '+':
				line = gutter + green.Render("+"+text)
			case '-':
				line = gutter + red.Render("-"+text)
			default:
				line = gutter + " " + text
			}
		}
		out = append(out, ansi.Truncate(cursor+line, width, "…"))
	}
	return pad(out, rows)
}

func number(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprint(n)
}

// pad joins lines, adding empty ones up to rows, so frames side by side are
// the same height.
func pad(lines []string, rows int) string {
	for len(lines) < rows {
		lines = append(lines, "")
	}
	return strings.Join(lines[:rows], "\n")
}
