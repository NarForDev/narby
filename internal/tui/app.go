// Package tui is Narby's terminal interface: a tab of chat per task, and a
// sessions overlay of tasks and repositories. It is a client of the
// supervisor, like the CLI, and runs CLI commands typed after "/".
package tui

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// Options configure the TUI.
type Options struct {
	Version  string
	Dir      string // the working directory Narby was started in
	StateDir string // the supervisor's state directory
	Exec     Exec
	Commands []Command // the CLI's commands, for the palette and "/" completion
}

// Command is a CLI command the TUI can run after "/".
type Command struct {
	Path  string // e.g. "task list"
	Short string // its one-line description
}

// pollEvery is how often tasks and approvals are refreshed.
var pollEvery = 2 * time.Second

// frameEvery is how often a running turn's spinner moves.
var frameEvery = 120 * time.Millisecond

// screen is one view on the stack: the tabs, then the sessions overlay, the
// review screen or the palette on top of them. Later views (files,
// dashboard) are further screens.
type screen interface {
	update(a *app, msg tea.Msg) tea.Cmd
	view(a *app, width, height int) string
	// output receives a line from a "/" command run on this screen.
	output(line transcript.Line)
}

type app struct {
	opts      Options
	c         client
	send      func(tea.Msg) // delivers messages from background goroutines
	screens   []screen
	tabs      *tabs // always the bottom screen
	width     int
	height    int
	slash     []slashEntry // what the "/" popup offers
	gen       int          // the latest follow's generation, unique among tabs
	animating bool         // a frameMsg is scheduled

	found   *supervisor.FoundProject // the cwd's repository; nil outside one
	looked  bool                     // found is known
	started bool                     // the user agreed to start a task from a first message

	tasks     []supervisor.TaskView
	approvals []store.Approval
	attention []store.Attention
	err       error // the last refresh error, shown until a refresh works

	cmdID     int
	cmdCancel context.CancelFunc    // the running "/" command, if any
	cmdOut    func(transcript.Line) // where it prints: the screen it was typed on
	cmdTask   int64                 // the tab's task it ran for, or 0
	cmdChat   *chat                 // the tab it was typed in, or nil
	archiving int64                 // the task it archives, if it is "task archive"
	reopen    bool                  // the running command changes that task's current chat
	switched  string                // and continues it with this provider
}

// Run starts the TUI and returns when the user quits.
func Run(ctx context.Context, opts Options, input io.Reader, output io.Writer) error {
	a := newApp(opts)
	p := tea.NewProgram(a, tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(output))
	a.send = p.Send
	_, err := p.Run()
	return err
}

func newApp(opts Options) *app {
	a := &app{opts: opts, c: client{version: opts.Version, dir: opts.StateDir}, width: 80, height: 24, tabs: newTabs()}
	a.screens = []screen{a.tabs}
	a.slash = slashEntries(opts.Commands)
	a.cmdOut = a.tabs.output
	return a
}

type tickMsg struct{}

func tick() tea.Cmd { return tea.Tick(pollEvery, func(time.Time) tea.Msg { return tickMsg{} }) }

type frameMsg struct{}

func nextFrame() tea.Cmd { return tea.Tick(frameEvery, func(time.Time) tea.Msg { return frameMsg{} }) }

func (a *app) Init() tea.Cmd {
	return tea.Batch(a.c.poll, a.find())
}

func (a *app) top() screen { return a.screens[len(a.screens)-1] }

func (a *app) push(s screen, cmd tea.Cmd) tea.Cmd {
	a.screens = append(a.screens, s)
	return cmd
}

func (a *app) pop() {
	if len(a.screens) > 1 {
		a.screens = a.screens[:len(a.screens)-1]
	}
}

func (a *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return a, a.quit()
		}
		// The focused screen owns its keys: an open palette closes itself.
		if _, open := a.top().(*palette); msg.String() == "ctrl+p" && !open {
			return a, a.push(newPalette(a.top()), nil)
		}
	case foundMsg, refreshMsg:
		if msg, ok := msg.(foundMsg); ok {
			a.found, a.looked = msg.found, true
		}
		var polled bool
		if msg, ok := msg.(refreshMsg); ok {
			a.err, polled = msg.err, msg.polled
			if msg.err == nil {
				a.tasks, a.approvals, a.attention = msg.tasks, msg.approvals, msg.attention
			}
		}
		// Every screen sees it (the tabs beneath an overlay too).
		var cmds []tea.Cmd
		for _, s := range a.screens {
			cmds = append(cmds, s.update(a, msg))
		}
		// A turn that ended in the focused tab has been seen.
		if id := a.openTask(); id != 0 && a.err == nil && a.unseen(id) {
			cmds = append(cmds, a.c.see(id))
		}
		if polled {
			cmds = append(cmds, tick())
		}
		return a, tea.Batch(cmds...)
	case eventMsg, followDoneMsg, settingsMsg, sentMsg, firstMsg:
		cmd := a.tabs.update(a, msg) // a tab's, whatever is on top
		if !a.animating && a.tabs.running() {
			a.animating = true
			cmd = tea.Batch(cmd, nextFrame())
		}
		return a, cmd
	case frameMsg:
		if a.animating = a.tabs.running(); a.animating {
			return a, nextFrame()
		}
		return a, nil
	case diffLoadedMsg, diffDoneMsg: // a review screen's, whatever is on top
		var cmds []tea.Cmd
		for _, s := range a.screens {
			if v, ok := s.(*diffView); ok {
				cmds = append(cmds, v.update(a, msg))
			}
		}
		return a, tea.Batch(cmds...)
	case tickMsg:
		return a, a.c.poll
	case outputMsg:
		if msg.id == a.cmdID {
			a.cmdOut(transcript.Line{Kind: transcript.Plain, Text: "│ " + msg.line})
		}
		return a, nil
	case commandDoneMsg:
		cmds := []tea.Cmd{a.c.refresh}
		if msg.id != a.cmdID {
			return a, a.c.refresh
		}
		a.cmdCancel = nil
		reopen, switched := a.reopen && msg.err == nil, a.switched
		a.reopen, a.switched = false, ""
		if msg.err != nil {
			a.cmdOut(errLine(msg.err))
		} else if a.archiving != 0 {
			cmds = append(cmds, a.checkArchived(a.archiving))
		}
		if a.found != nil && a.found.Project == nil { // "/repo add ." may have registered it
			cmds = append(cmds, a.find())
		}
		switch {
		case reopen && switched != "": // the new chat continues the shown one
			cmds = append(cmds, a.tabs.carry(a, a.cmdTask, switched))
		case reopen: // the tab's current chat changed: show that one
			cmds = append(cmds, a.tabs.reload(a, a.cmdTask))
		case a.cmdTask != 0: // the command may have changed its settings
			cmds = append(cmds, readSettings(a.c, a.cmdTask))
		}
		return a, tea.Batch(cmds...)
	case archivedMsg: // an archived task's tab would be blank: task.list leaves it out
		return a, a.tabs.drop(a, msg.task)
	}
	return a, a.top().update(a, msg)
}

// quit ends every follow and the running command, then the program.
func (a *app) quit() tea.Cmd {
	a.tabs.stop()
	if a.cmdCancel != nil {
		a.cmdCancel()
	}
	return tea.Quit
}

func (a *app) View() tea.View {
	var body string
	if a.width < 40 || a.height < 10 {
		body = "Terminal too small. Resize to at least 40×10.\nCtrl+C quits."
	} else {
		body = a.top().view(a, a.width, a.height)
	}
	v := tea.NewView(body)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion // the wheel scrolls; Shift+drag selects
	return v
}

// task returns the latest known state of a task.
func (a *app) task(id int64) (supervisor.TaskView, bool) {
	for _, t := range a.tasks {
		if t.ID == id {
			return t, true
		}
	}
	return supervisor.TaskView{}, false
}

// waiting counts pending approvals, for task id or (id 0) all tasks.
func (a *app) waiting(id int64) int {
	n := 0
	for _, ap := range a.approvals {
		if id == 0 || ap.TaskID == id {
			n++
		}
	}
	return n
}

// command runs a "/" line typed on the current screen. In a chat, task is
// the open task, filled in for commands that take one.
func (a *app) command(line string, task int64) tea.Cmd {
	out, owner := a.top().output, (*chat)(nil)
	if a.top() == a.tabs { // it prints into this tab, even after a switch
		owner = a.tabs.focused()
		out = owner.output
	}
	out(transcript.Line{Kind: transcript.Prompt, Text: "⌘ " + transcript.Clean(line)})
	args, err := splitArgs(strings.TrimPrefix(line, "/"))
	if err != nil {
		out(errLine(err))
		return nil
	}
	if len(args) == 0 {
		args = []string{"help"}
	}
	if args[0] == "fork" {
		args = append([]string{"chat", "fork"}, args[1:]...)
	}
	if args[0] == "switch" {
		if args = a.switchCommand(args, task, out); args == nil {
			return nil
		}
	}
	switch args[0] {
	case "quit", "exit":
		return a.quit()
	case "sessions", "home":
		return a.sessions()
	case "new":
		return a.newTask(args[1:], out)
	case "review":
		if len(args) == 1 { // its subcommands still run the CLI's
			return a.openReview(task, out)
		}
	case "chat":
		if len(args) >= 2 && chatSubcommands[args[1]] {
			// Managing chats is a CLI command; switching reopens this task's chat.
			a.reopen = task != 0 && args[1] != "list"
			if args[1] == "select" && task != 0 && len(args) == 3 { // "/chat select <chat>" in a chat
				args = []string{"chat", "select", strconv.FormatInt(task, 10), args[2]}
			}
			break
		}
		if task != 0 {
			args = withTask(args, task)
		}
		var id int64
		if len(args) == 2 {
			if _, err := fmt.Sscan(args[1], &id); err == nil {
				return a.openTab(id)
			}
		}
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ usage: /chat <task-id>"})
		return nil
	case "attention":
		alerts := a.alerts()
		if len(alerts) == 0 {
			out(transcript.Line{Kind: transcript.Plain, Text: "Nothing needs you."})
			return nil
		}
		for _, al := range alerts {
			out(transcript.Line{Kind: al.kind, Text: a.alertLine(al)})
		}
		out(transcript.Line{Kind: transcript.Plain, Text: "/chat <task> opens one."})
		return nil
	case "help":
		out(transcript.Line{Kind: transcript.Plain, Text: "Type a message to the agent, or / and any narby command: /task list, /diff, /check run …"})
		out(transcript.Line{Kind: transcript.Plain, Text: `Also /new "title", /sessions, /chat <task>, /attention, /quit. Commands in a tab use its task when none is given.`})
		out(transcript.Line{Kind: transcript.Plain, Text: "/chat list, /chat new, /chat select <chat> and /chat fork (/fork) manage a task's chats; one at a time runs a turn."})
		out(transcript.Line{Kind: transcript.Plain, Text: "In a tab, /model lists models; /model <id> [effort] and /effort <level> choose them for the next turn."})
		out(transcript.Line{Kind: transcript.Plain, Text: "/switch <provider> (claude, codex, ollama) continues the tab's chat with another agent; it gets the conversation as text."})
		out(transcript.Line{Kind: transcript.Plain, Text: "Alt+1..9 or Alt+←/→ switch tabs, Ctrl+T opens one, Ctrl+W closes one (its agent keeps running), Ctrl+O lists sessions."})
	case "ui":
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ this is the UI"})
		return nil
	case "model", "effort":
		if args = a.settingsCommand(args, task); args == nil {
			return nil
		}
		task = 0 // the task id is filled in already
	}
	if task != 0 {
		args = withTask(args, task)
	}
	if readsStdin(args) {
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ - reads standard input, which commands here do not get: run narby " + transcript.Clean(strings.Join(args, " ")) + " in a terminal"})
		return nil
	}
	if len(args) >= 2 {
		if why, ok := unavailable[args[0]+" "+args[1]]; ok {
			out(transcript.Line{Kind: transcript.Bad, Text: "✗ not available here: " + why})
			return nil
		}
	}
	if a.cmdCancel != nil {
		a.cmdCancel()
	}
	a.cmdID++
	ctx, cancel := context.WithCancel(context.Background())
	a.cmdCancel, a.cmdOut, a.cmdTask, a.cmdChat = cancel, out, task, owner
	a.archiving = 0
	if len(args) >= 3 && args[0] == "task" && args[1] == "archive" {
		a.archiving, _ = strconv.ParseInt(args[2], 10, 64)
	}
	return runCommand(ctx, a.opts.Exec, a.send, a.cmdID, args)
}

// settingsCommand turns "/model" and "/effort" into CLI commands: "/model"
// lists the open task's provider's models, "/model <id> [effort]" and
// "/effort <level>" set the task's ("" resets to the default). It reports nil
// after explaining a misuse.
func (a *app) settingsCommand(args []string, task int64) []string {
	out := a.top().output
	if args[0] == "model" && len(args) == 1 {
		if i := a.tabs.index(task); task != 0 && i >= 0 && a.tabs.list[i].settings != nil {
			return []string{"models", "--provider", a.tabs.list[i].settings.Provider}
		}
		return []string{"models"}
	}
	if task == 0 {
		out(transcript.Line{Kind: transcript.Bad, Text: "✗ open a task's tab to choose its " + args[0]})
		return nil
	}
	set := []string{"task", "set", strconv.FormatInt(task, 10)}
	switch {
	case args[0] == "model" && len(args) <= 3:
		set = append(set, "--model", args[1])
		if len(args) == 3 {
			set = append(set, "--effort", args[2])
		}
		return set
	case args[0] == "effort" && len(args) == 2:
		return append(set, "--effort", args[1])
	}
	out(transcript.Line{Kind: transcript.Bad, Text: "✗ usage: /model [<id> [effort]] or /effort <level>"})
	return nil
}

// cancelCommand stops the running "/" command if it was typed in tab c; it
// reports whether one was.
func (a *app) cancelCommand(c *chat) bool {
	if a.cmdCancel == nil || a.cmdChat != c {
		return false
	}
	a.cmdCancel()
	a.cmdCancel = nil
	a.cmdID++ // ignore what it still prints
	a.cmdOut(transcript.Line{Kind: transcript.Warn, Text: "■ cancelled"})
	return true
}

// archivedMsg reports that a task a command archived is archived.
type archivedMsg struct{ task int64 }

// checkArchived reports archivedMsg if the task is archived now; "task
// archive --help" succeeds without archiving.
func (a *app) checkArchived(task int64) tea.Cmd {
	return func() tea.Msg {
		var t supervisor.TaskView
		if a.c.call("task.show", map[string]int64{"id": task}, &t) != nil || t.ArchivedAt == nil {
			return nil
		}
		return archivedMsg{task}
	}
}

// openTab closes any overlay and focuses the task's tab, opening one.
func (a *app) openTab(id int64) tea.Cmd {
	a.screens = a.screens[:1]
	return a.tabs.open(a, id)
}

// sessions shows the sessions overlay over the tabs.
func (a *app) sessions() tea.Cmd {
	a.screens = a.screens[:1]
	h := newHome()
	h.place(a)
	return a.push(h, a.c.refresh)
}

// openTask is the focused tab's task when the tabs are on top, or 0.
func (a *app) openTask() int64 {
	if a.top() == a.tabs {
		return a.tabs.focused().id
	}
	return 0
}

// project is the cwd's registered repository id, or 0.
func (a *app) project() int64 {
	if a.found == nil || a.found.Project == nil {
		return 0
	}
	return a.found.Project.ID
}

// errLine shows an error, which may quote agent or repository text, cleaned
// of terminal control.
func errLine(err error) transcript.Line {
	return transcript.Line{Kind: transcript.Bad, Text: "✗ " + transcript.Clean(err.Error())}
}

// render wraps and colors lines to width. A reply takes its provider's
// color, or reply when it names none.
func render(lines []transcript.Line, width int, reply lipgloss.Style) string {
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		style := kindStyle[l.Kind]
		if l.Kind == transcript.Reply {
			style = reply
			if s, ok := providerStyle[l.Provider]; ok {
				style = s
			}
		}
		if l.Kind == transcript.Plain {
			style = diffStyle(l.Text, style)
		}
		b.WriteString(style.Render(lipgloss.Wrap(l.Text, width, " ")))
	}
	return b.String()
}
