package tui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/suki/internal/ipc"
	"github.com/NarForDev/suki/internal/supervisor"
	"github.com/NarForDev/suki/internal/transcript"
)

// home is the sessions overlay over the tabs. It lists the attention queue,
// then tasks that are not done, newest first, then "+ New task"; the cursor
// moves over both lists. It opens a task in a tab, registers the cwd's
// repository, and creates and starts tasks, each only on a key press.
type home struct {
	cursor  int
	placed  bool   // the cursor was placed on the cwd's repository once
	mode    string // "", "new" (typing a title), "start" (confirming), "command"
	confirm supervisor.TaskView
	input   textinput.Model
	out     []transcript.Line // the latest command's output
	note    transcript.Line   // a one-line result or error
}

func newHome() *home {
	in := textinput.New()
	in.Prompt = "> "
	return &home{input: in}
}

type foundMsg struct {
	found *supervisor.FoundProject
	err   error
}

func (a *app) find() tea.Cmd {
	return func() tea.Msg {
		var f supervisor.FoundProject
		err := a.c.call("project.find", map[string]string{"path": a.opts.Dir}, &f)
		if ipcErr, ok := err.(*ipc.Error); ok && ipcErr.Code == "bad_request" {
			return foundMsg{} // not in a git repository
		}
		if err != nil {
			return foundMsg{err: err}
		}
		return foundMsg{found: &f}
	}
}

// openMsg opens a task's chat once it is ready.
type openMsg struct {
	task int64
	err  error
}

// items are the tasks shown, and nil for "+ New task" when a repository is known.
func (h *home) items(a *app) []*supervisor.TaskView {
	var items []*supervisor.TaskView
	for i := range a.tasks {
		if a.tasks[i].State != "done" {
			items = append(items, &a.tasks[i])
		}
	}
	slices.Reverse(items)
	if a.project() != 0 {
		items = append(items, nil)
	}
	return items
}

func (h *home) prefill(text string) tea.Cmd {
	h.mode, h.input.Placeholder = "command", ""
	h.input.SetValue(strings.TrimPrefix(text, "/"))
	h.input.CursorEnd()
	return h.input.Focus()
}

func (h *home) output(l transcript.Line) {
	h.out = append(h.out, l)
	if len(h.out) > 12 {
		h.out = h.out[len(h.out)-12:]
	}
}

func (h *home) update(a *app, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case foundMsg:
		if msg.err != nil {
			h.note = transcript.Line{Kind: transcript.Bad, Text: "✗ " + msg.err.Error()}
		}
		h.place(a)
	case refreshMsg:
		h.place(a)
	case openMsg:
		if msg.err != nil {
			h.note = transcript.Line{Kind: transcript.Bad, Text: "✗ " + msg.err.Error()}
			return a.c.refresh
		}
		return tea.Batch(a.c.refresh, a.openTab(msg.task))
	case tea.KeyPressMsg:
		return h.key(a, msg)
	}
	return nil
}

// place puts the cursor on the cwd repository's newest task, once.
func (h *home) place(a *app) {
	if h.placed || a.found == nil || a.tasks == nil {
		return
	}
	h.placed = true
	for i, t := range h.items(a) {
		if t == nil || t.ProjectID == a.project() {
			h.cursor = len(a.alerts()) + i
			return
		}
	}
}

func (h *home) key(a *app, msg tea.KeyPressMsg) tea.Cmd {
	alerts, items := a.alerts(), h.items(a)
	switch h.mode {
	case "new", "command":
		switch msg.String() {
		case "esc":
			h.mode = ""
			return nil
		case "enter":
			text, mode := strings.TrimSpace(h.input.Value()), h.mode
			h.mode = ""
			h.input.Reset()
			if text == "" {
				return nil
			}
			if mode == "command" {
				return a.command("/"+strings.TrimPrefix(text, "/"), 0)
			}
			return h.create(a, text)
		}
		var cmd tea.Cmd
		h.input, cmd = h.input.Update(msg)
		return cmd
	case "start":
		h.mode = ""
		if msg.String() == "y" {
			return h.start(a, h.confirm.ID)
		}
		return nil
	}
	switch msg.String() {
	case "esc", "ctrl+o":
		a.pop()
	case "q":
		return a.quit()
	case "up", "k":
		h.cursor = max(h.cursor-1, 0)
	case "down", "j":
		h.cursor = min(h.cursor+1, len(alerts)+len(items)-1)
	case "n":
		if a.project() != 0 {
			h.mode, h.input.Placeholder = "new", "task title"
			return h.input.Focus()
		}
	case "r":
		if a.found != nil && a.found.Project == nil {
			return a.c.do("project.add", map[string]string{"path": a.found.Root}, nil, func(err error) tea.Msg {
				if err != nil {
					return openMsg{err: err}
				}
				return a.find()()
			})
		}
	case "/":
		h.mode, h.input.Placeholder = "command", "suki command, e.g. repo list"
		return h.input.Focus()
	case "enter":
		if h.cursor < len(alerts) {
			return a.openTab(alerts[h.cursor].task)
		}
		if h.cursor >= len(alerts)+len(items) {
			return nil
		}
		t := items[h.cursor-len(alerts)]
		switch {
		case t == nil:
			h.mode, h.input.Placeholder = "new", "task title"
			return h.input.Focus()
		case t.State == "backlog":
			h.mode, h.confirm = "start", *t
		default:
			return a.openTab(t.ID)
		}
	}
	return nil
}

// create creates a task in the cwd's repository and starts it.
func (h *home) create(a *app, title string) tea.Cmd {
	h.note = transcript.Line{Kind: transcript.Plain, Text: "Creating the task and its worktree…"}
	return createTask(a, map[string]any{"project": a.project(), "title": title})
}

// newTask is "/new": it creates a task in the cwd's repository from the
// title and `task new` flags in args, and starts it.
func (a *app) newTask(args []string, out func(transcript.Line)) tea.Cmd {
	switch {
	case a.found == nil:
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ " + a.emptyHint()})
		return nil
	case a.project() == 0:
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ /repo add . registers " + a.repoName() + " first; or type a message to start a task"})
		return nil
	}
	params, err := newTaskParams(args)
	if err != nil {
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ " + err.Error()})
		return nil
	}
	params["project"] = a.project()
	out(transcript.Line{Kind: transcript.Plain, Text: "Creating the task and its worktree…"})
	return createTask(a, params)
}

// newTaskFlags are the `task new` flags "/new" takes, by their supervisor
// parameter.
var newTaskFlags = map[string]string{
	"provider": "provider", "preset": "preset", "model": "model", "effort": "effort", "personality": "personality",
	"objective": "objective", "criterion": "criteria", "from-branch": "from_branch", "from-pr": "from_pr",
	"from-issue": "from_issue", "base": "base",
}

// newTaskParams reads "/new"'s title and flags as task.create parameters.
func newTaskParams(args []string) (map[string]any, error) {
	params := map[string]any{}
	var title string
	var criteria []string
	for i := 0; i < len(args); i++ {
		flag, ok := strings.CutPrefix(args[i], "--")
		if !ok {
			if title != "" {
				return nil, errors.New(`usage: /new "title" [--provider name] [task new flags]; quote a title of several words`)
			}
			title = args[i]
			continue
		}
		name, value, inline := strings.Cut(flag, "=")
		key, known := newTaskFlags[name]
		if !known {
			return nil, fmt.Errorf("/new does not take --%s", name)
		}
		if !inline {
			if i+1 == len(args) {
				return nil, fmt.Errorf("--%s needs a value", name)
			}
			i++
			value = args[i]
		}
		switch key {
		case "criteria":
			criteria = append(criteria, value)
		case "from_pr", "from_issue":
			n, err := strconv.Atoi(value)
			if err != nil {
				return nil, fmt.Errorf("--%s takes a number", name)
			}
			params[key] = n
		default:
			params[key] = value
		}
	}
	if title == "" && params["from_pr"] == nil && params["from_issue"] == nil {
		return nil, errors.New(`usage: /new "title" [--provider name] [task new flags]`)
	}
	params["title"], params["criteria"] = title, criteria
	return params, nil
}

// createTask creates a task and starts it, reporting openMsg. It runs in the
// background, so it must not touch the model.
func createTask(a *app, params map[string]any) tea.Cmd {
	return func() tea.Msg {
		var t supervisor.TaskView
		if err := a.c.call("task.create", params, &t); err != nil {
			return openMsg{err: err}
		}
		return startTask(a, t.ID)()
	}
}

// start starts a backlog task, creating its worktree, then opens it.
func (h *home) start(a *app, id int64) tea.Cmd {
	h.note = transcript.Line{Kind: transcript.Plain, Text: fmt.Sprintf("Creating task %d's worktree…", id)}
	return startTask(a, id)
}

// startTask runs in the background, so it must not touch the model.
func startTask(a *app, id int64) tea.Cmd {
	return a.c.do("task.start", map[string]int64{"id": id}, nil, func(err error) tea.Msg {
		return openMsg{task: id, err: err}
	})
}

func (h *home) view(a *app, width, height int) string {
	var b strings.Builder
	now := time.Now()
	fmt.Fprintf(&b, "%s %s\n\n", bold.Render("Sessions"), faint.Render(a.opts.Version))
	alerts, items := a.alerts(), h.items(a)
	if len(alerts) > 0 {
		b.WriteString(bold.Render("Needs you") + "\n")
		for i, al := range alerts {
			cursor := "  "
			if i == h.cursor {
				cursor = "▸ "
			}
			b.WriteString(cursor + kindStyle[al.kind].Render(a.alertLine(al)) + "\n")
		}
		b.WriteString("\n" + bold.Render("Tasks") + "\n")
	}
	if len(items) == 0 {
		b.WriteString("No tasks yet.\n")
	}
	titleWidth := 0
	for _, t := range items {
		if t != nil {
			titleWidth = max(titleWidth, lipgloss.Width(transcript.Clean(t.Title)))
		}
	}
	for i, t := range items {
		i += len(alerts)
		cursor := "  "
		if i == h.cursor {
			cursor = "▸ "
		}
		if t == nil {
			fmt.Fprintf(&b, "%s+   New task in %s\n", cursor, a.found.Project.Name)
			continue
		}
		state := t.State
		switch {
		case t.Running:
			state = "running"
		case t.State == "active":
			state = "idle"
		}
		if n := a.waiting(t.ID); n > 0 {
			state += yellow.Render(fmt.Sprintf(" · %d waiting for you", n))
		}
		if t.Queued > 0 {
			state += fmt.Sprintf(" · %d queued", t.Queued)
		}
		title := transcript.Clean(t.Title)
		title += strings.Repeat(" ", titleWidth-lipgloss.Width(title))
		line := fmt.Sprintf("%s#%-3d %s  %s  %s", cursor, t.ID, title, faint.Render(t.ProjectName), state)
		if d := a.details(*t, now); d != "" {
			line += faint.Render(" · ") + d
		}
		if i == h.cursor {
			line = bold.Render(line)
		}
		b.WriteString(ansi.Truncate(line, width-4, "…") + "\n")
	}
	b.WriteString("\n")
	switch {
	case !a.looked:
	case a.found == nil:
		b.WriteString(faint.Render("Not in a git repository: cd into one, or /repo add <path>.") + "\n")
	case a.found.Project == nil:
		fmt.Fprintf(&b, "%s is not registered. %s\n", transcript.Clean(a.found.Root), bold.Render("r registers it"))
	}
	if a.err != nil {
		b.WriteString(red.Render("✗ "+a.err.Error()) + "\n")
	}
	if h.note.Text != "" {
		b.WriteString(render([]transcript.Line{h.note}, width-4, lipgloss.NewStyle()) + "\n")
	}
	if len(h.out) > 0 {
		b.WriteString(render(h.out, width-4, lipgloss.NewStyle()) + "\n")
	}
	switch h.mode {
	case "new", "command":
		b.WriteString(h.input.View() + "\n" + faint.Render("Enter confirm · Esc cancel"))
	case "start":
		fmt.Fprintf(&b, "Start task %d? This creates its worktree and branch. [y/N]", h.confirm.ID)
	default:
		b.WriteString(faint.Render("↑↓ move · Enter open · n new task · / command · Esc close · q quit"))
	}
	return frame(b.String(), width)
}
