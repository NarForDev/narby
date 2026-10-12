package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/NarForDev/suki/internal/ipc"
	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/supervisor"
	"github.com/NarForDev/suki/internal/transcript"
)

// chat shows one task's session and talks to its agent. The transcript is
// rebuilt from stored events, then followed while a turn runs.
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

// sentMsg reports a message sent to the agent.
type sentMsg struct{ err error }

// settingsMsg is a task's provider and settings, read from the supervisor.
type settingsMsg struct {
	task     int64
	settings supervisor.TaskSettings
	chatName string
}

// readSettings reads the task's settings; a failure leaves the header as it was.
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
		return settingsMsg{task, s, name}
	}
}

func newChat(id int64) *chat {
	in := textinput.New()
	in.Prompt = "> "
	in.Placeholder = "message the agent, or / for commands"
	in.SetSuggestions(suggestions)
	in.ShowSuggestions = true
	c := &chat{id: id, input: in, vp: viewport.New()}
	c.input.Focus()
	return c
}

// suggestions completes "/" commands (Tab accepts while typing one).
var suggestions = func() []string {
	var s []string
	for _, c := range taskCommands {
		s = append(s, "/"+strings.Join(c, " "))
	}
	return append(s, "/home", "/attention", "/help", "/quit", "/model", "/effort", "/models", "/task list", "/task new", "/repo list", "/repo add",
		"/check add", "/check list", "/approvals", "/codex status", "/codex login", "/status", "/doctor", "/roadmap")
}()

// start begins following the session from where this chat left off.
func (c *chat) start(a *app) tea.Cmd {
	if c.following {
		return nil
	}
	c.following = true
	c.gen++
	gen, after := c.gen, c.lastSeq
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	return tea.Batch(c.input.Focus(), func() tea.Msg {
		err := a.c.follow(ctx, c.id, after, func(e store.Event) { a.send(eventMsg{gen, e}) })
		return followDoneMsg{gen, err}
	})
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
			c.settings, c.chatName = &msg.settings, msg.chatName
		}
	case sentMsg:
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
		c.add(lines...)
	}
}

func (c *chat) key(a *app, msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if c.asking && c.approval != nil {
		decision := map[string]string{"y": "accept", "n": "decline", "c": "cancel"}[key]
		switch {
		case decision != "":
			id := c.approval.ApprovalID
			c.asking = false
			return a.c.do("approval.decide", map[string]any{"id": id, "decision": decision}, nil, func(err error) tea.Msg { return sentMsg{err} })
		case key == "tab":
			c.asking = false
		}
		return nil
	}
	text := strings.TrimSpace(c.input.Value())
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
			return a.c.do("turn.stop", map[string]int64{"task": c.id}, nil, func(err error) tea.Msg { return sentMsg{err} })
		case !c.running && text == "":
			if c.cancel != nil {
				c.cancel()
			}
			a.pop()
			return a.c.see(c.id)
		}
		return nil
	case "tab":
		switch {
		case strings.HasPrefix(text, "/"):
			// the input completes the command
		case c.approval != nil && text == "":
			c.asking = true
			return nil
		case c.running && text != "":
			c.input.Reset()
			return a.c.do("turn.start", map[string]any{"task": c.id, "text": text, "queue": true}, nil, func(err error) tea.Msg { return sentMsg{err} })
		}
	case "enter":
		if text == "" {
			return nil
		}
		c.input.Reset()
		if strings.HasPrefix(text, "/") {
			return a.command(text, c.id)
		}
		return c.send(a, text)
	}
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(msg)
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
				return sentMsg{err}
			}
		}
		return sentMsg{a.c.call("turn.start", map[string]any{"task": id, "text": text}, nil)}
	}
}

func (c *chat) view(a *app, width, height int) string {
	t, _ := a.task(c.id)
	state := "idle"
	switch {
	case c.stopping:
		state = "stopping"
	case c.running:
		state = "running"
	}
	header := fmt.Sprintf("#%d %s · %s · %s", c.id, transcript.Clean(t.Title), t.ProjectName, state)
	if t.Workspace != nil {
		header += " · " + t.Workspace.Branch
	}
	if c.chatName != "" {
		header += " · " + c.chatName
	}
	if s := c.settings; s != nil {
		header += " · " + s.Label()
	}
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
	if t.Queued > 0 {
		footer = append(footer, faint.Render(fmt.Sprintf("⧗ %d queued for after this turn", t.Queued)))
	}
	if a.err != nil {
		footer = append(footer, red.Render("✗ "+a.err.Error()))
	}
	hints := "Enter send · / commands · PgUp/PgDn scroll · Esc home"
	if c.running {
		hints = "Enter add to this turn · Tab queue for next · Esc stop"
	}
	footer = append(footer, c.input.View(), faint.Render(hints))

	content := render(c.lines, width)
	if c.live != "" {
		content += "\n" + render([]transcript.Line{{Text: c.live}}, width)
	}
	atBottom := c.vp.AtBottom()
	c.vp.SetWidth(width)
	c.input.SetWidth(max(width-4, 10))
	c.vp.SetHeight(max(height-2-len(footer), 1))
	c.vp.SetContent(content)
	if atBottom {
		c.vp.GotoBottom()
	}
	return bold.Render(header) + "\n" + faint.Render(strings.Repeat("─", width)) + "\n" + c.vp.View() + "\n" + strings.Join(footer, "\n")
}
