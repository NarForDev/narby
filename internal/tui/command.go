package tui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
)

// Exec runs one CLI command line, writing its output to out. The CLI passes
// it in, so every command works in the TUI without being written twice.
type Exec func(ctx context.Context, args []string, out io.Writer) error

// taskCommands take a task id first; in a chat it is filled in when omitted.
var taskCommands = [][]string{
	{"diff"}, {"stop"}, {"steer"}, {"queue"},
	{"chat", "new"}, {"chat", "list"}, {"chat", "select"}, {"chat", "fork"}, {"chat"},
	{"check", "run"}, {"check", "results"},
	{"review", "mark"}, {"review", "status"}, {"review", "agent"}, {"review", "agents"},
	{"task", "show"}, {"task", "set"}, {"task", "note"}, {"task", "goal"}, {"task", "done"}, {"task", "start"},
	{"task", "edit"}, {"task", "archive"}, {"task", "restore"}, {"task", "stack"},
	{"workspace", "remove"},
	{"run"}, {"copy"},
	{"task", "instructions"},
	{"plan", "start"}, {"plan", "show"}, {"plan", "approve"}, {"plan", "cancel"},
	{"commit"}, {"push"}, {"update"}, {"ci"}, {"export"},
	{"comment", "add"}, {"comment", "list"},
	{"pr", "create"}, {"pr", "comments"}, {"pr", "reply"}, {"pr", "fix"}, {"pr", "merge"},
	{"todo", "add"}, {"todo", "list"},
	{"stack", "show"}, {"stack", "restack"}, {"stack", "retarget"},
	{"github", "events"},
}

// notTask are subcommands of a taskCommands entry that do not take a task.
var notTask = map[string]bool{"copy preview": true}

// fixedArgs are task commands' arguments after the task id, for those whose
// first one may be a number: given only that many, they take the tab's task,
// so "/plan approve 3" approves plan 3 and "/steer 42" sends "42".
var fixedArgs = map[string]int{"plan approve": 1, "pr reply": 2, "steer": 1, "task note": 1}

// chatSubcommands manage a task's chats; "/chat" followed by any other word
// opens a task's chat.
var chatSubcommands = map[string]bool{"new": true, "list": true, "select": true, "fork": true}

// unavailable would take over the terminal or never return.
var unavailable = map[string]string{
	"supervisor run": "the supervisor runs in the background already",
}

// splitArgs splits a command line into arguments, honoring single and double
// quotes.
func splitArgs(line string) ([]string, error) {
	var args []string
	var cur strings.Builder
	var quote rune
	inArg := false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote, inArg = r, true
		case r == ' ' || r == '\t':
			if inArg {
				args, inArg = append(args, cur.String()), false
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args, nil
}

// withTask inserts task after a task command's name when the next argument
// is not already a number, or the command has no more than its fixedArgs.
func withTask(args []string, task int64) []string {
	if len(args) > 1 && notTask[args[0]+" "+args[1]] {
		return args
	}
	for _, prefix := range taskCommands {
		if len(args) < len(prefix) || !equal(args[:len(prefix)], prefix) {
			continue
		}
		rest := args[len(prefix):]
		n, fixed := fixedArgs[strings.Join(prefix, " ")]
		if len(rest) > 0 && !(fixed && len(rest) <= n) {
			if _, err := strconv.ParseInt(rest[0], 10, 64); err == nil {
				return args
			}
		}
		out := append(append(append([]string{}, prefix...), strconv.FormatInt(task, 10)), rest...)
		return out
	}
	return args
}

// readsStdin reports a lone "-" before any "--": the CLI's "read standard
// input", which a command run here does not get.
func readsStdin(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-":
			return true
		}
	}
	return false
}

func equal(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return len(a) == len(b)
}

// outputMsg is a line a running command printed; doneMsg ends it.
type outputMsg struct {
	id   int
	line string
}

type commandDoneMsg struct {
	id  int
	err error
}

// lineWriter sends each complete line to the program. It asks for color, so
// diffs are colored as in a terminal.
type lineWriter struct {
	mu   sync.Mutex
	id   int
	buf  bytes.Buffer
	send func(tea.Msg)
}

func (w *lineWriter) Color() bool { return true }

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	for {
		line, err := w.buf.ReadString('\n')
		if err != nil {
			w.buf.WriteString(line) // incomplete: keep for the next write
			return len(p), nil
		}
		w.send(outputMsg{w.id, strings.TrimRight(line, "\r\n")})
	}
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf.Len() > 0 {
		w.send(outputMsg{w.id, w.buf.String()})
		w.buf.Reset()
	}
}

// runCommand runs args in the background, streaming its output.
func runCommand(ctx context.Context, exec Exec, send func(tea.Msg), id int, args []string) tea.Cmd {
	return func() tea.Msg {
		w := &lineWriter{id: id, send: send}
		err := exec(ctx, args, w)
		w.flush()
		return commandDoneMsg{id, err}
	}
}
