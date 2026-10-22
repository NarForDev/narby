package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/suki/internal/ipc"
	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/supervisor"
	"github.com/NarForDev/suki/internal/transcript"
	"github.com/NarForDev/suki/internal/workspace"
)

// chat shows one task's session and talks to its agent; it is one tab. The
// transcript is rebuilt from stored events, then followed while a turn
// runs. A chat with id 0 is an empty tab, which only runs "/" commands.
type chat struct {
	id       int64
	lines    []transcript.Line
	live     string // message text streaming in
	running  bool
	stopping bool
	approval *transcript.Data // the pending approval shown, if any
	asking   bool             // keys answer the approval, not the input
	input    textinput.Model
	vp       viewport.Model
	settings *supervisor.TaskSettings // the provider and model of its next turns, once read
	chatName string                   // "chat 2 of 3" when the task has several chats
	planning bool                     // the task is in plan mode
	provider string                   // the agent its turns ran with, from turn.started

	confirm string // a first message waiting for "start a task?"

	pick    int  // the highlighted popup entry
	noPopup bool // Esc closed the popup for this "/" line

	following bool
	gen       int   // ignores events from an earlier follow
	lastSeq   int64 // follows resume after it
	cancel    context.CancelFunc
}

type eventMsg struct {
	gen int
	e   store.Event
}

type followDoneMsg struct {
	gen int
	err error
}

// sentMsg reports a message sent to a task's agent.
type sentMsg struct {
	task int64
	err  error
}

// settingsMsg is a task's provider and settings, read from the supervisor.
type settingsMsg struct {
	task     int64
	settings supervisor.TaskSettings
	chatName string
	planning bool
}

// readSettings reads the task's settings, chats and plan state; a failure
// leaves the status line as it was.
func readSettings(c client, task int64) tea.Cmd {
	return func() tea.Msg {
		var s supervisor.TaskSettings
		if c.call("task.settings", map[string]int64{"task": task}, &s) != nil {
			return nil
		}
		var chats []store.ChatInfo
		name := ""
		if c.call("chat.list", map[string]int64{"task": task}, &chats) == nil && len(chats) > 1 {
			for _, ch := range chats {
				if ch.Current {
					name = fmt.Sprintf("chat %d of %d", ch.ID, len(chats))
				}
			}
		}
		var plan store.Plan // a task without a plan is not planning
		planning := c.call("plan.show", map[string]int64{"task": task}, &plan) == nil && plan.State == "planning"
		return settingsMsg{task, s, name, planning}
	}
}

func newChat(id int64) *chat {
	in := textinput.New()
	in.Prompt = "> "
	in.Placeholder = "message the agent, or / for commands"
	c := &chat{id: id, input: in, vp: viewport.New()}
	c.input.Focus()
	return c
}

// open loads the task's transcript and settings.
func (c *chat) open(a *app) tea.Cmd {
	if c.id == 0 {
		return nil
	}
	return tea.Batch(c.start(a), readSettings(a.c, c.id))
}

// start begins following the session from where this chat left off.
func (c *chat) start(a *app) tea.Cmd {
	if c.following || c.id == 0 {
		return nil
	}
	c.following = true
	a.gen++
	c.gen = a.gen
	gen, after := c.gen, c.lastSeq
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	return func() tea.Msg {
		err := a.c.follow(ctx, c.id, after, func(e store.Event) { a.send(eventMsg{gen, e}) })
		return followDoneMsg{gen, err}
	}
}

// stop ends the follow; what it still sends is ignored.
func (c *chat) stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.gen = 0
}

func (c *chat) output(l transcript.Line) { c.add(l) }

func (c *chat) prefill(text string) tea.Cmd {
	c.asking = false
	c.input.SetValue(text)
	c.input.CursorEnd()
	return c.input.Focus()
}

func (c *chat) add(lines ...transcript.Line) {
	c.lines = append(c.lines, lines...)
}

func (c *chat) update(a *app, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case eventMsg:
		if msg.gen == c.gen {
			c.event(msg.e)
			if msg.e.Type == "turn.completed" { // the turn may have changed the plan
				return readSettings(a.c, c.id)
			}
		}
	case followDoneMsg:
		if msg.gen != c.gen {
			return nil
		}
		c.following = false
		var ipcErr *ipc.Error
		if errors.As(msg.err, &ipcErr) && ipcErr.Code == "lagged" {
			return c.start(a)
		}
		if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
			c.add(transcript.Line{Kind: transcript.Bad, Text: "✗ " + msg.err.Error()})
		}
	case refreshMsg:
		// A turn started elsewhere (a queued message, another terminal).
		if t, ok := a.task(c.id); ok && t.Running && !c.following {
			return c.start(a)
		}
	case settingsMsg:
		if msg.task == c.id {
			c.settings, c.chatName, c.planning = &msg.settings, msg.chatName, msg.planning
		}
	case sentMsg:
		if msg.task != c.id {
			return nil
		}
		if msg.err != nil {
			c.add(transcript.Line{Kind: transcript.Bad, Text: "✗ " + msg.err.Error()})
		}
		return tea.Batch(a.c.refresh, c.start(a))
	case tea.KeyPressMsg:
		return c.key(a, msg)
	case tea.MouseWheelMsg:
		var cmd tea.Cmd
		c.vp, cmd = c.vp.Update(msg)
		return cmd
	}
	return nil
}

func (c *chat) event(e store.Event) {
	if e.Seq > 0 {
		c.lastSeq = e.Seq
	}
	d, err := transcript.Decode(e)
	if err != nil {
		return
	}
	switch e.Type {
	case "delta":
		c.live += transcript.Clean(d.Text)
		return
	case "message":
		c.live = ""
	case "turn.started":
		c.running = true
		if d.Provider != "" {
			c.provider = d.Provider
		}
	case "turn.completed":
		c.running, c.stopping, c.approval, c.asking, c.live = false, false, nil, false, ""
	case "approval":
		c.approval, c.asking = &d, true
	case "approval.decided":
		if c.approval != nil && c.approval.ApprovalID == d.ApprovalID {
			c.approval, c.asking = nil, false
		}
	}
	lines, err := transcript.Format(e)
	if err == nil {
		for i := range lines {
			if lines[i].Kind == transcript.Reply {
				lines[i].Provider = c.provider
			}
		}
		c.add(lines...)
	}
}

// replyStyle colors the agent's replies by its provider: the one its turns
// ran with, or, before any turn names it, the one its next turn uses. A
// chat stays with one provider.
func (c *chat) replyStyle() lipgloss.Style { return providerStyle[c.replyProvider()] }

func (c *chat) replyProvider() string {
	if c.provider == "" && c.settings != nil {
		return c.settings.Provider
	}
	return c.provider
}

// switchCommand turns "/switch <provider>" into the command that moves the
// tab's task to that provider: a fork that continues its conversation, or,
// before there is one, a new chat. It returns nil after reporting misuse.
func (a *app) switchCommand(args []string, task int64, out func(transcript.Line)) []string {
	switch {
	case len(args) != 2:
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ usage: /switch <provider>, such as /switch claude"})
		return nil
	case task == 0:
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ open a task's tab to switch its provider"})
		return nil
	}
	if c := a.tabs.focused(); c.id == task && c.settings != nil && c.settings.Provider == args[1] {
		out(transcript.Line{Kind: transcript.Plain, Text: "This chat is already with " + args[1] + "."})
		return nil
	}
	sub := "fork"
	if c := a.tabs.focused(); c.id == task && c.lastSeq == 0 {
		sub = "new"
	}
	a.switched = args[1]
	return []string{"chat", sub, "--provider", args[1]}
}

// popup is the commands matching a "/" line being typed, unless Esc closed
// it or an approval has the keys.
func (c *chat) popup(a *app) []slashEntry {
	query, ok := strings.CutPrefix(c.input.Value(), "/")
	if !ok || c.noPopup || c.asking && c.approval != nil {
		return nil
	}
	return a.slashMatches(query)
}

// complete puts a popup entry in the input, ready for its arguments.
func (c *chat) complete(e slashEntry) {
	c.input.SetValue("/" + e.line + " ")
	c.input.CursorEnd()
	c.pick = 0
}

func (c *chat) key(a *app, msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if c.asking && c.approval != nil {
		decision := map[string]string{"y": "accept", "n": "decline", "c": "cancel"}[key]
		switch {
		case decision != "":
			id, task := c.approval.ApprovalID, c.id
			c.asking = false
			return a.c.do("approval.decide", map[string]any{"id": id, "decision": decision}, nil, func(err error) tea.Msg { return sentMsg{task, err} })
		case key == "tab":
			c.asking = false
		}
		return nil
	}
	if c.confirm != "" { // "Start a task with this message?"
		text := c.confirm
		switch key {
		case "y", "enter":
			c.confirm, a.started = "", true
			return c.first(a, text)
		case "n", "esc":
			c.confirm = ""
			return c.prefill(text)
		}
		return nil
	}
	text := strings.TrimSpace(c.input.Value())
	if ms := c.popup(a); len(ms) > 0 {
		c.pick = min(c.pick, len(ms)-1)
		switch key {
		case "up":
			c.pick = max(c.pick-1, 0)
			return nil
		case "down":
			c.pick = min(c.pick+1, len(ms)-1)
			return nil
		case "esc":
			c.noPopup = true
			return nil
		case "tab":
			c.complete(ms[c.pick])
			return nil
		case "enter":
			// Enter runs a line that is exactly the highlighted command,
			// and otherwise completes it, like Tab.
			if text != "/"+ms[c.pick].line {
				c.complete(ms[c.pick])
				return nil
			}
		}
	}
	switch key {
	case "pgup", "pgdown":
		var cmd tea.Cmd
		c.vp, cmd = c.vp.Update(msg)
		return cmd
	case "esc":
		switch {
		case a.cancelCommand():
		case c.running && !c.stopping:
			c.stopping = true
			task := c.id
			return a.c.do("turn.stop", map[string]int64{"task": task}, nil, func(err error) tea.Msg { return sentMsg{task, err} })
		}
		return nil // idle: Esc does nothing
	case "tab":
		switch {
		case c.approval != nil && text == "":
			c.asking = true
			return nil
		case c.running && text != "" && !strings.HasPrefix(text, "/"):
			c.input.Reset()
			task := c.id
			return a.c.do("turn.start", map[string]any{"task": task, "text": text, "queue": true}, nil, func(err error) tea.Msg { return sentMsg{task, err} })
		}
		return nil
	case "enter":
		if text == "" {
			return nil
		}
		c.input.Reset()
		c.noPopup = false
		if strings.HasPrefix(text, "/") {
			return a.command(text, c.id)
		}
		if c.id == 0 {
			switch {
			case a.found == nil: // nowhere to create a task
				c.add(transcript.Line{Kind: transcript.Warn, Text: a.emptyHint()})
			case a.started:
				return c.first(a, text)
			default: // the first time, creating a worktree needs a yes
				c.confirm = text
			}
			return nil
		}
		return c.send(a, text)
	}
	before := c.input.Value()
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(msg)
	if v := c.input.Value(); v != before {
		c.pick = 0
		if !strings.HasPrefix(v, "/") {
			c.noPopup = false
		}
	}
	return cmd
}

// send starts a turn with text, or steers the running one. If the turn ended
// meanwhile, the text starts a new turn instead.
func (c *chat) send(a *app, text string) tea.Cmd {
	running, id := c.running, c.id
	return func() tea.Msg {
		if running {
			err := a.c.call("turn.steer", map[string]any{"task": id, "text": text}, nil)
			var ipcErr *ipc.Error
			if !errors.As(err, &ipcErr) || ipcErr.Code != "conflict" {
				return sentMsg{id, err}
			}
		}
		return sentMsg{id, a.c.call("turn.start", map[string]any{"task": id, "text": text}, nil)}
	}
}

// firstMsg reports a task started from an empty tab's first message: its
// tab opens, and a message that could not be sent goes back in its input.
type firstMsg struct {
	task   int64
	text   string
	copied *workspace.CopyResult // files copied into the new worktree, if any
	err    error
}

// first starts a task from an empty tab's first message: it registers the
// cwd's repository if needed, creates a task titled from text, starts it
// (creating its worktree) and sends text as its first turn.
func (c *chat) first(a *app, text string) tea.Cmd {
	c.add(transcript.Line{Kind: transcript.Plain, Text: "Starting a task and its worktree…"})
	root, project := a.found.Root, a.project()
	return func() tea.Msg {
		if project == 0 {
			var p supervisor.ProjectView
			if err := a.c.call("project.add", map[string]string{"path": root}, &p); err != nil {
				return firstMsg{text: text, err: err}
			}
			project = p.ID
		}
		var t supervisor.TaskView
		if err := a.c.call("task.create", map[string]any{"project": project, "title": titleFrom(text)}, &t); err != nil {
			return firstMsg{text: text, err: err}
		}
		var started supervisor.TaskView
		if err := a.c.call("task.start", map[string]int64{"id": t.ID}, &started); err != nil {
			return firstMsg{task: t.ID, text: text, err: err}
		}
		err := a.c.call("turn.start", map[string]any{"task": t.ID, "text": text}, nil)
		return firstMsg{task: t.ID, text: text, copied: started.Copied, err: err}
	}
}

// titleFrom is a task title from a first message: its first line, cut at a
// word near 60 characters.
func titleFrom(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > 60 {
		cut := string(r[:60])
		if i := strings.LastIndex(cut, " "); i > 30 {
			cut = cut[:i]
		}
		line = cut + "…"
	}
	return line
}

// emptyHint tells an empty tab how to start.
func (a *app) emptyHint() string {
	switch {
	case !a.looked:
		return "Ctrl+O opens a task."
	case a.found == nil:
		return "Start Suki in a git repository to create tasks there, or Ctrl+O to open one."
	}
	return "Type a message to start a task in " + a.repoName() + ", / for commands, or Ctrl+O to open one."
}

// repoName names the cwd's repository: its registered name, or its folder.
func (a *app) repoName() string {
	if a.found.Project != nil {
		return transcript.Clean(a.found.Project.Name)
	}
	return transcript.Clean(filepath.Base(a.found.Root))
}

func (c *chat) view(a *app, width, height int) string {
	t, _ := a.task(c.id)
	header := "New chat"
	if a.found != nil {
		header += " in " + a.repoName()
	}
	if c.id != 0 {
		state := "idle"
		switch {
		case c.stopping:
			state = "stopping"
		case c.running:
			state = "running"
		}
		header = transcript.Clean(t.Title) + " · " + state
	}
	header = bold.Render(header)
	if n := a.waiting(0) - a.waiting(c.id); n > 0 {
		header += yellow.Render(fmt.Sprintf(" · %d waiting in other tasks", n))
	}

	var footer []string
	if c.approval != nil {
		hint := "y accept · n decline · c cancel turn · Tab back to typing"
		if !c.asking {
			hint = "Tab to answer"
		}
		footer = append(footer, yellow.Render("? approval waiting: "+transcript.Clean(c.approval.Detail)), faint.Render("  "+hint))
	}
	if c.confirm != "" {
		what := "a worktree and branch"
		if a.project() == 0 {
			what += ", and registers " + a.repoName()
		}
		footer = append(footer, yellow.Render("? Start a task in "+a.repoName()+" with this message? It creates "+what+"."),
			faint.Render("  Enter or y start · n or Esc edit the message"))
	}
	if t.Queued > 0 {
		footer = append(footer, faint.Render(fmt.Sprintf("⧗ %d queued for after this turn", t.Queued)))
	}
	if a.err != nil {
		footer = append(footer, red.Render("✗ "+a.err.Error()))
	}
	// The framed popup sits above the framed input, taking rows from the
	// transcript only: header, divider, input and its border, status and one
	// transcript row stay.
	// With nothing typed after "/", every command shows under its group's name.
	if ms := c.popup(a); len(ms) > 0 && height-len(footer)-10 > 0 {
		popup := slashWindow(ms, c.pick, min(12, height-len(footer)-9), c.input.Value() == "/")
		for i, l := range popup {
			popup[i] = ansi.Truncate(l, width-4, "…")
		}
		footer = append(footer, frame(strings.Join(popup, "\n"), width))
	}
	footer = append(footer, frame(c.input.View(), width), c.status(a, t, width))
	foot := strings.Join(footer, "\n")

	var content string
	if c.id == 0 {
		content = faint.Render(lipgloss.Wrap(a.emptyHint(), width, " ")) + "\n"
	}
	content += render(c.lines, width, c.replyStyle())
	if c.live != "" {
		content += "\n" + render([]transcript.Line{{Kind: transcript.Reply, Text: c.live}}, width, c.replyStyle())
	}
	atBottom := c.vp.AtBottom()
	c.vp.SetWidth(width)
	c.input.SetWidth(max(width-6, 10)) // inside the frame, after "> "
	c.vp.SetHeight(max(height-2-lipgloss.Height(foot), 1))
	c.vp.SetContent(content)
	if atBottom {
		c.vp.GotoBottom()
	}
	return ansi.Truncate(header, width, "…") + "\n" + faint.Render(strings.Repeat("─", width)) + "\n" + c.vp.View() + "\n" + foot
}

// status is the line under the input: the next turn's provider and
// settings, the branch, plan mode and the current chat, then key hints at
// the right, cut to width.
func (c *chat) status(a *app, t supervisor.TaskView, width int) string {
	var parts []string
	if s := c.settings; s != nil {
		parts = append(parts, s.Label())
	}
	if t.Workspace != nil && t.Workspace.Branch != "" {
		parts = append(parts, transcript.Clean(t.Workspace.Branch))
	}
	if c.planning {
		parts = append(parts, "plan mode")
	}
	if c.chatName != "" {
		parts = append(parts, c.chatName)
	}
	left := strings.Join(parts, " · ")
	hints := "Ctrl+T new · Ctrl+O sessions · Ctrl+P palette"
	if c.running {
		hints = "Enter steer · Tab queue · Esc stop"
	}
	room := width - lipgloss.Width(hints) - 2
	line := ansi.Truncate(left, width, "…")
	if room >= 10 {
		left = ansi.Truncate(left, room, "…")
		line = left + strings.Repeat(" ", width-lipgloss.Width(left)-lipgloss.Width(hints)) + hints
	}
	// The provider's name, which leads, is in its replies' color.
	if s := c.settings; s != nil {
		if style, ok := providerStyle[s.Provider]; ok && strings.HasPrefix(line, s.Provider) {
			return style.Render(s.Provider) + faint.Render(line[len(s.Provider):])
		}
	}
	return faint.Render(line)
}
