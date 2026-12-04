package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/narby/internal/transcript"
)

// tabs is the bottom screen: a row of tabs, one chat per task, over the
// focused tab's chat. Tabs the user opened stay until closed; a task that is
// running a turn or needs the user gets a tab of its own, unless the user
// closed it and it has not newly needed them since. Every tab follows its
// task, so switching shows a current transcript without fetching it again.
type tabs struct {
	list   []*chat // a chat with id 0 is an empty tab
	active int
	closed map[int64]closedTab
	placed bool // the launch tab was chosen
}

// closedTab is what a task showed when its tab was closed: the tab returns
// on its own only for another running turn or an attention entry not here.
type closedTab struct {
	turn   int64
	alerts map[string]bool
}

func newTabs() *tabs {
	return &tabs{list: []*chat{newChat(0)}, closed: map[int64]closedTab{}}
}

func (t *tabs) focused() *chat { return t.list[t.active] }

// running reports whether any tab's turn is running.
func (t *tabs) running() bool {
	return slices.ContainsFunc(t.list, func(c *chat) bool { return c.running })
}

func (t *tabs) output(l transcript.Line) { t.focused().output(l) }

func (t *tabs) prefill(text string) tea.Cmd { return t.focused().prefill(text) }

// index is the position of the task's tab, or -1.
func (t *tabs) index(task int64) int {
	return slices.IndexFunc(t.list, func(c *chat) bool { return c.id == task })
}

func (t *tabs) update(a *app, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if cmd, ok := t.key(a, msg); ok {
			return cmd
		}
		return t.focused().update(a, msg)
	case tea.MouseWheelMsg:
		return t.focused().update(a, msg)
	case openMsg:
		if msg.err != nil {
			t.focused().add(errLine(msg.err))
			return a.c.refresh
		}
		return tea.Batch(a.c.refresh, a.openTab(msg.task))
	case firstMsg:
		cmds := []tea.Cmd{a.c.refresh, a.find()} // the repository may be newly registered
		if msg.task == 0 {
			t.focused().add(errLine(msg.err))
			return tea.Batch(append(cmds, t.focused().prefill(msg.text))...)
		}
		cmds = append(cmds, a.openTab(msg.task))
		c := t.list[t.active]
		if i := t.index(msg.task); i >= 0 {
			c = t.list[i]
		}
		if msg.copied != nil {
			c.add(transcript.Line{Kind: transcript.Plain, Text: "  " + transcript.Clean(msg.copied.Summary())})
		}
		if msg.err != nil { // the task exists; its first message was not sent
			c.add(errLine(msg.err))
			cmds = append(cmds, c.prefill(msg.text))
		}
		return tea.Batch(cmds...)
	}
	// Every chat sees the rest and keeps what is its own.
	var cmds []tea.Cmd
	for _, c := range t.list {
		cmds = append(cmds, c.update(a, msg))
	}
	switch msg.(type) {
	case refreshMsg, foundMsg:
		cmds = append(cmds, t.sync(a))
	}
	return tea.Batch(cmds...)
}

func (t *tabs) key(a *app, msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch k := msg.Keystroke(); k {
	case "ctrl+t":
		if i := t.index(0); i >= 0 {
			return t.focus(a, i), true
		}
		t.list = append(t.list, newChat(0))
		return t.focus(a, len(t.list)-1), true
	case "ctrl+w":
		return t.close(a), true
	case "ctrl+o":
		return a.sessions(), true
	case "ctrl+tab", "alt+right", "ctrl+pgdown":
		return t.focus(a, (t.active+1)%len(t.list)), true
	case "ctrl+shift+tab", "alt+left", "ctrl+pgup":
		return t.focus(a, (t.active+len(t.list)-1)%len(t.list)), true
	default:
		if len(k) == 5 && strings.HasPrefix(k, "alt+") && k[4] >= '1' && k[4] <= '9' {
			if i := int(k[4] - '1'); i < len(t.list) {
				return t.focus(a, i), true
			}
			return nil, true
		}
	}
	return nil, false
}

// focus switches to tab i; a turn that ended there has now been seen.
func (t *tabs) focus(a *app, i int) tea.Cmd {
	t.active = i
	c := t.focused()
	if c.id != 0 && a.unseen(c.id) {
		return tea.Batch(c.input.Focus(), a.c.see(c.id))
	}
	return c.input.Focus()
}

// open focuses the task's tab, or opens one: in the focused tab if it is
// empty, else a new tab.
func (t *tabs) open(a *app, task int64) tea.Cmd {
	delete(t.closed, task)
	if i := t.index(task); i >= 0 {
		return t.focus(a, i)
	}
	c := newChat(task)
	if empty := t.focused(); empty.id == 0 {
		c.input.SetValue(empty.input.Value()) // keep what was typed there
		t.list[t.active] = c
	} else {
		t.list = append(t.list, c)
	}
	return tea.Batch(t.focus(a, t.index(task)), c.open(a))
}

// reload reopens a task's tab on its current chat.
func (t *tabs) reload(a *app, task int64) tea.Cmd {
	i := t.index(task)
	if i < 0 {
		return nil
	}
	t.list[i].stop()
	t.list[i] = newChat(task)
	return t.list[i].open(a)
}

// carry reopens the task's tab on its new current chat, which continues the
// conversation shown with provider: the transcript stays, with a note.
func (t *tabs) carry(a *app, task int64, provider string) tea.Cmd {
	i := t.index(task)
	if i < 0 {
		return nil
	}
	old := t.list[i]
	old.stop()
	c := newChat(task)
	written := old.replyProvider()
	for _, l := range old.lines {
		if l.Kind == transcript.Reply && l.Provider == "" {
			l.Provider = written
		}
		c.lines = append(c.lines, l)
	}
	c.add(transcript.Line{Kind: transcript.Warn, Text: "⇄ switched to " + provider + "; it continues this conversation"})
	t.list[i] = c
	return c.open(a)
}

// close hides the focused tab; its agent keeps running. The last tab gives
// way to an empty one.
func (t *tabs) close(a *app) tea.Cmd {
	c := t.focused()
	c.stop()
	if c.id != 0 {
		cl := closedTab{alerts: map[string]bool{}}
		if at, ok := a.attentionOf(c.id); ok {
			cl.turn = at.TurnID
		}
		for _, key := range alertKeys(a.alerts())[c.id] {
			cl.alerts[key] = true
		}
		t.closed[c.id] = cl
	}
	t.list = slices.Delete(t.list, t.active, t.active+1)
	if len(t.list) == 0 {
		t.list = []*chat{newChat(0)}
	}
	return t.focus(a, min(t.active, len(t.list)-1))
}

// drop closes the task's tab wherever it is, keeping the focus on the tab
// that had it.
func (t *tabs) drop(a *app, task int64) tea.Cmd {
	i := t.index(task)
	if i < 0 {
		return nil
	}
	t.list[i].stop()
	t.list = slices.Delete(t.list, i, i+1)
	if len(t.list) == 0 {
		t.list = []*chat{newChat(0)}
	}
	if t.active > i {
		t.active--
	}
	t.active = min(t.active, len(t.list)-1)
	t.focused().add(transcript.Line{Kind: transcript.Plain, Text: fmt.Sprintf("Task %d archived; its tab closed.", task)})
	return t.focus(a, t.active)
}

// stop ends every tab's follow, before quitting.
func (t *tabs) stop() {
	for _, c := range t.list {
		c.stop()
	}
}

// alertKeys are each task's attention entries, as text that changes when
// the entry does.
func alertKeys(alerts []alert) map[int64][]string {
	keys := map[int64][]string{}
	for _, al := range alerts {
		keys[al.task] = append(keys[al.task], al.mark+" "+al.text)
	}
	return keys
}

// sync opens the launch tab once the repository and tasks are known, then
// gives each task that is running or needs the user a tab, without focusing
// it.
func (t *tabs) sync(a *app) tea.Cmd {
	if a.tasks == nil || !a.looked {
		return nil
	}
	var cmds []tea.Cmd
	first, launched := !t.placed, false
	if first {
		t.placed = true
		if id := a.launchTask(); id != 0 {
			cmds, launched = append(cmds, t.open(a, id)), true
		}
	}
	keys := alertKeys(a.alerts())
	for _, task := range a.tasks {
		if task.State == "done" || t.index(task.ID) >= 0 || !task.Running && len(keys[task.ID]) == 0 {
			continue
		}
		if cl, ok := t.closed[task.ID]; ok {
			at, _ := a.attentionOf(task.ID)
			if !(task.Running && at.TurnID != cl.turn) && !slices.ContainsFunc(keys[task.ID], func(k string) bool { return !cl.alerts[k] }) {
				continue
			}
			delete(t.closed, task.ID)
		}
		c := newChat(task.ID)
		t.list = append(t.list, c)
		cmds = append(cmds, c.open(a))
	}
	// Without a launch task, the empty first tab gives way to tasks that
	// appeared on their own.
	if first && !launched && len(t.list) > 1 && t.list[0].id == 0 && len(t.list[0].lines) == 0 {
		t.list = t.list[1:]
	}
	return tea.Batch(cmds...)
}

// launchTask is the launch repository's newest task that has a worktree to
// chat in (not done, not in the backlog), or 0.
func (a *app) launchTask() int64 {
	project := a.project()
	for i := len(a.tasks) - 1; i >= 0 && project != 0; i-- {
		if t := a.tasks[i]; t.ProjectID == project && t.State != "done" && t.State != "backlog" {
			return t.ID
		}
	}
	return 0
}

// view shows the row of tabs only once there are several.
func (t *tabs) view(a *app, width, height int) string {
	if len(t.list) == 1 {
		return t.focused().view(a, width, height)
	}
	return t.bar(a, width) + "\n" + t.focused().view(a, width, height-1)
}

// bar is the row of tabs. Those that do not fit around the focused one are
// counted at either end.
func (t *tabs) bar(a *app, width int) string {
	marks := map[int64]string{}
	ready := map[int64]bool{}
	for _, al := range a.alerts() {
		switch {
		case al.mark == "✓":
			ready[al.task] = true
		case marks[al.task] == "":
			marks[al.task] = kindStyle[al.kind].Render(al.mark)
		}
	}
	labels := make([]string, len(t.list))
	for i, c := range t.list {
		mark, text := "", "new"
		if c.id != 0 {
			task, _ := a.task(c.id)
			mark = marks[c.id]
			switch {
			case mark != "":
			case task.Running || c.running:
				mark = "●"
			case ready[c.id]:
				mark = green.Render("✓")
			}
			if mark != "" {
				mark += " "
			}
			text = fmt.Sprintf("#%d %s", c.id, ansi.Truncate(transcript.Clean(task.Title), 18, "…"))
		}
		if i == t.active {
			labels[i] = bold.Render("[") + mark + bold.Render(text+"]")
		} else {
			labels[i] = " " + mark + text + " "
		}
	}
	more := func(lo, hi int) (string, string) {
		var left, right string
		if lo > 0 {
			left = faint.Render(fmt.Sprintf("‹ %d more ", lo))
		}
		if hi < len(labels) {
			right = faint.Render(fmt.Sprintf(" %d more ›", len(labels)-hi))
		}
		return left, right
	}
	fits := func(lo, hi int) bool {
		left, right := more(lo, hi)
		w := lipgloss.Width(left+right) + 2 // " +"
		for _, l := range labels[lo:hi] {
			w += lipgloss.Width(l) + 1
		}
		return w <= width
	}
	lo, hi := t.active, t.active+1
	for grew := true; grew; {
		grew = false
		if hi < len(labels) && fits(lo, hi+1) {
			hi, grew = hi+1, true
		}
		if lo > 0 && fits(lo-1, hi) {
			lo, grew = lo-1, true
		}
	}
	left, right := more(lo, hi)
	return ansi.Truncate(left+strings.Join(labels[lo:hi], " ")+right+faint.Render(" +"), width, "…")
}
