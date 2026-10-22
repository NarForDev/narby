package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/suki/internal/codex/codextest"
	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/supervisor"
	"github.com/NarForDev/suki/internal/transcript"
)

func TestMain(m *testing.M) {
	codextest.Main()
	pollEvery = 100 * time.Millisecond
	// A poll still in flight after a test stops its supervisor must not start
	// another: that would run this test binary again.
	launch = func(string) error { return errors.New("tests start their own supervisor") }
	os.Exit(m.Run())
}

// serve runs a supervisor with the fake Codex and returns its state directory.
func serve(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "suki") // short: socket paths have a length limit
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- supervisor.Run(ctx, supervisor.Config{Dir: dir, Version: "test", Codex: codextest.Command(t, codextest.Options{})})
	}()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	conn, err := supervisor.Connect(ctx, dir, "test", func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	return dir
}

func newRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "--allow-empty", "-m", "initial"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return repo
}

// harness drives the app as Bubble Tea would: it runs commands in the
// background and feeds their messages back into Update, one at a time.
type harness struct {
	t    *testing.T
	a    *app
	msgs chan tea.Msg

	mu  sync.Mutex
	ran [][]string // commands passed to Exec
}

func start(t *testing.T, dir, cwd string) *harness {
	h := &harness{t: t, msgs: make(chan tea.Msg, 4096)}
	h.a = newApp(Options{Version: "test", Dir: cwd, StateDir: dir, Exec: h.exec, Commands: []Command{
		{Path: "task list", Short: "List tasks"}, {Path: "repo list", Short: "List repositories"}, {Path: "diff", Short: "Show a task's changes"},
	}})
	h.a.send = func(m tea.Msg) { h.msgs <- m }
	h.update(tea.WindowSizeMsg{Width: 100, Height: 40})
	h.run(h.a.Init())
	return h
}

func (h *harness) exec(ctx context.Context, args []string, out io.Writer) error {
	h.mu.Lock()
	h.ran = append(h.ran, args)
	h.mu.Unlock()
	fmt.Fprintf(out, "ran: %s\npartial", strings.Join(args, " "))
	return nil
}

func (h *harness) run(cmd tea.Cmd) {
	if cmd != nil {
		go func() { h.msgs <- cmd() }()
	}
}

func (h *harness) update(msg tea.Msg) {
	switch msg := msg.(type) {
	case nil:
	case tea.BatchMsg:
		for _, cmd := range msg {
			h.run(cmd)
		}
	case tea.QuitMsg:
	default:
		_, cmd := h.a.Update(msg)
		h.run(cmd)
	}
}

func (h *harness) view() string { return ansi.Strip(h.a.View().Content) }

// until processes messages until the view contains want.
func (h *harness) until(want string) {
	h.t.Helper()
	deadline := time.After(20 * time.Second)
	for !strings.Contains(h.view(), want) {
		select {
		case msg := <-h.msgs:
			h.update(msg)
		case <-deadline:
			h.t.Fatalf("view never showed %q:\n%s", want, h.view())
		}
	}
}

// key presses a named key ("enter", "ctrl+w", "alt+right", "alt+2"), or
// types the text k.
func (h *harness) key(k string) {
	codes := map[string]rune{"enter": tea.KeyEnter, "tab": tea.KeyTab, "esc": tea.KeyEscape, "down": tea.KeyDown,
		"up": tea.KeyUp, "left": tea.KeyLeft, "right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown}
	for prefix, mod := range map[string]tea.KeyMod{"ctrl+": tea.ModCtrl, "alt+": tea.ModAlt} {
		if name, ok := strings.CutPrefix(k, prefix); ok && name != "" {
			code, named := codes[name]
			if !named {
				code = rune(name[0])
			}
			h.update(tea.KeyPressMsg{Code: code, Mod: mod})
			return
		}
	}
	if code, ok := codes[k]; ok {
		h.update(tea.KeyPressMsg{Code: code})
		return
	}
	for _, r := range k {
		h.update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// typeLine types text and presses Enter.
func (h *harness) typeLine(text string) {
	h.key(text)
	h.key("enter")
}

func TestHomeRegistersARepositoryAndStartsATask(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	h := start(t, dir, repo)
	h.until("Type a message to start a task in")
	h.typeLine(`/new "Fix login"`)
	h.until("✗ /repo add . registers")
	h.key("ctrl+o")
	h.until("r registers it") // the long path wraps inside the frame
	h.key("r")
	h.until("+   New task in")
	h.key("n")
	h.typeLine("Fix login")
	h.until("Fix login · idle")
	h.until("suki/1-fix-login")
}

func TestChatTurnApprovalSteerQueueAndStop(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	var task supervisor.TaskView
	for _, step := range []struct {
		method string
		params any
		out    any
	}{
		{"project.add", map[string]string{"path": repo}, nil},
		{"task.create", map[string]any{"project": 1, "title": "Fix"}, &task},
		{"task.start", map[string]int64{"id": 1}, nil},
	} {
		if err := c.call(step.method, step.params, step.out); err != nil {
			t.Fatal(err)
		}
	}
	h := start(t, dir, repo)
	h.until("Fix · idle") // the repository's latest task opens first

	h.typeLine("run the tests")
	h.until("? approval waiting: go test ./...")
	h.key("y")
	h.until("Tests pass.")
	h.until("✓ turn completed")

	h.typeLine("wait for me")
	h.until("Working.")
	h.typeLine("focus on tests")
	h.until("Noted: focus on tests")
	h.key("later")
	h.key("tab")
	h.until("⧗ 1 queued for after this turn")
	h.key("esc")
	h.until("■ turn interrupted")
	h.until("· idle")

	h.key("esc") // idle with an empty input: nothing
	h.until("Fix · ")
	h.key("ctrl+o")
	h.until("1 queued")
}

func TestChatCommandsSwitchTheOpenChat(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	for _, call := range [][2]any{
		{"project.add", map[string]string{"path": repo}},
		{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		{"task.start", map[string]int64{"id": 1}},
		{"chat.new", map[string]int64{"task": 1}},
		{"chat.new", map[string]int64{"task": 1}},
	} {
		if err := c.call(call[0].(string), call[1], nil); err != nil {
			t.Fatal(err)
		}
	}
	h := start(t, dir, repo)
	h.until("Fix · idle")
	h.typeLine("/chat 1")
	h.until("chat 2 of 2")
	// The CLI command selects the chat (the harness only records it, so it
	// is selected here); the chat view then reopens on it.
	if err := c.call("chat.select", map[string]int64{"task": 1, "chat": 1}, nil); err != nil {
		t.Fatal(err)
	}
	h.typeLine("/chat select 1")
	h.until("chat 1 of 2")
	h.typeLine("/chat list")
	h.until("│ ran: chat list 1")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.ran) != 2 || strings.Join(h.ran[0], " ") != "chat select 1 1" {
		t.Fatalf("ran: %q", h.ran)
	}
}

func TestSlashCommandsRunThroughExec(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	for _, call := range [][2]any{
		{"project.add", map[string]string{"path": repo}},
		{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		{"task.start", map[string]int64{"id": 1}},
	} {
		if err := c.call(call[0].(string), call[1], nil); err != nil {
			t.Fatal(err)
		}
	}
	h := start(t, dir, repo)
	h.until("Fix · idle")
	h.typeLine("/repo list")
	h.until("│ ran: repo list")
	h.until("│ partial") // output without a final newline is shown too
	h.key("ctrl+t")
	h.until("[new]")
	h.typeLine("/chat")
	h.until("✗ usage: /chat <task-id>")

	h.typeLine("/chat 1")
	h.until("[#1 Fix]")
	h.typeLine("/diff --stat")
	h.until("│ ran: diff 1 --stat")
	h.typeLine(`/task note "two words"`)
	h.until("│ ran: task note 1 two words")
	h.typeLine("/supervisor run")
	h.until("✗ not available here")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.ran) != 3 {
		t.Fatalf("ran: %q", h.ran)
	}
}

func TestSplitArgsAndWithTask(t *testing.T) {
	args, err := splitArgs(`check add 1 test -- go test "./a b" 'x y'`)
	if err != nil || !slices.Equal(args, []string{"check", "add", "1", "test", "--", "go", "test", "./a b", "x y"}) {
		t.Fatalf("split: %q %v", args, err)
	}
	if _, err := splitArgs(`note "open`); err == nil {
		t.Fatal("unterminated quote accepted")
	}
	for _, c := range []struct{ in, want []string }{
		{[]string{"diff"}, []string{"diff", "7"}},
		{[]string{"check", "run", "test"}, []string{"check", "run", "7", "test"}},
		{[]string{"task", "show", "3"}, []string{"task", "show", "3"}},
		{[]string{"repo", "list"}, []string{"repo", "list"}},
		{[]string{"check"}, []string{"check"}},
		{[]string{"chat", "list"}, []string{"chat", "list", "7"}},
		{[]string{"chat", "fork", "--at", "9"}, []string{"chat", "fork", "7", "--at", "9"}},
		{[]string{"copy", "--force"}, []string{"copy", "7", "--force"}},
		{[]string{"copy", "preview", "1"}, []string{"copy", "preview", "1"}}, // takes a repository
	} {
		if got := withTask(c.in, 7); !slices.Equal(got, c.want) {
			t.Errorf("withTask(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// untilGone processes messages until the view no longer contains text.
func (h *harness) untilGone(text string) {
	h.t.Helper()
	deadline := time.After(20 * time.Second)
	for strings.Contains(h.view(), text) {
		select {
		case msg := <-h.msgs:
			h.update(msg)
		case <-deadline:
			h.t.Fatalf("view still shows %q:\n%s", text, h.view())
		}
	}
}

func TestAttentionQueue(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	for _, call := range [][2]any{
		{"project.add", map[string]string{"path": repo}},
		{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		{"task.start", map[string]int64{"id": 1}},
		{"check.add", map[string]any{"repo": 1, "name": "lint", "argv": []string{"git", "no-such-command"}}},
		{"turn.start", map[string]any{"task": 1, "text": "please fail"}},
		{"task.create", map[string]any{"project": 1, "title": "Docs"}},
		{"task.start", map[string]int64{"id": 2}},
	} {
		if err := c.call(call[0].(string), call[1], nil); err != nil {
			t.Fatal(err)
		}
	}
	h := start(t, dir, repo)
	h.until("[#2 Docs]")
	h.until(" ✗ #1 Fix ") // a tab of its own, in the background
	h.key("ctrl+o")
	h.until("✗ #1   Fix  turn failed: model unavailable")

	conn, err := c.connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Stream(context.Background(), "check.run", map[string]any{"task": 1}, func(json.RawMessage) error { return nil }); err != nil {
		t.Fatal(err)
	}
	h.until("✗ #1   Fix  checks failing: lint")
	h.until("idle · codex · suki/1-fix · now · ✗ 0/1 checks") // the dashboard row
	if v := h.view(); strings.Index(v, "turn failed") > strings.Index(v, "checks failing") {
		t.Fatalf("failed turns come before failing checks:\n%s", v)
	}

	// Enter on the first entry focuses its tab, which marks the turn seen.
	h.key("enter")
	h.until("[✗ #1 Fix]")
	h.untilGone("Needs you")
	h.key("ctrl+o")
	h.until("Needs you")
	h.untilGone("turn failed")
	h.until("checks failing: lint") // until a run passes

	h.key("esc")
	h.key("alt+1") // a turn ending in a background tab is not seen
	h.until("[#2 Docs]")
	if err := c.call("turn.start", map[string]any{"task": 1, "text": "hello"}, nil); err != nil {
		t.Fatal(err)
	}
	h.key("ctrl+o")
	h.until("✓ #1   Fix  turn completed, ready for review")
	h.key("/")
	h.typeLine("attention")
	h.until("/chat <task> opens one.")
}

func TestAgo(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{0, "now"}, {59 * time.Second, "now"}, {time.Minute, "1m ago"}, {59 * time.Minute, "59m ago"},
		{time.Hour, "1h ago"}, {47 * time.Hour, "1d ago"}, {72 * time.Hour, "3d ago"},
	} {
		if got := ago(c.d); got != c.want {
			t.Errorf("ago(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestDetails(t *testing.T) {
	now := time.Now()
	a := newApp(Options{})
	a.attention = []store.Attention{{TaskID: 1, Provider: "claude", ActiveAt: now.Add(-3 * time.Hour), PassedChecks: 2}}
	task := supervisor.TaskView{Task: store.Task{ID: 1, UpdatedAt: now}, Workspace: &store.Workspace{Branch: "suki/1-x"}}
	if got := ansi.Strip(a.details(task, now)); got != "claude · suki/1-x · 3h ago · ✓ 2/2 checks" {
		t.Fatalf("details: %q", got)
	}
	// Without a session or checks: the task's own update time.
	task.ID, task.Workspace = 2, nil
	if got := ansi.Strip(a.details(task, now.Add(5*time.Minute))); got != "5m ago" {
		t.Fatalf("details without a session: %q", got)
	}
}

func TestCommandPalette(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	for _, call := range [][2]any{
		{"project.add", map[string]string{"path": repo}},
		{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		{"task.start", map[string]int64{"id": 1}},
	} {
		if err := c.call(call[0].(string), call[1], nil); err != nil {
			t.Fatal(err)
		}
	}
	h := start(t, dir, repo)
	h.until("Fix · idle")

	// A command fills the input, for its arguments; Enter then runs it.
	h.key("ctrl+p")
	h.until("Command palette")
	h.key("rl")
	h.until("▸ /repo list  List repositories")
	h.key("enter")
	h.until("> /repo list")
	h.key("enter")
	h.until("│ ran: repo list")

	// An action runs at once; Esc and Ctrl+P close the palette.
	h.key("ctrl+p")
	h.key("esc")
	h.untilGone("Command palette")
	h.key("ctrl+p")
	h.key("ctrl+p")
	h.untilGone("Command palette")
	h.key("ctrl+p")
	h.key("zzzz")
	h.until("No match.")
	h.key("down") // nothing to move to or run
	h.key("enter")
	h.until("No match.")
	h.key("esc")
	h.key("ctrl+p")
	h.key("open 1")
	h.until("▸ Open #1 Fix")
	h.key("enter")
	h.untilGone("Command palette")
	h.until("Fix · ")

	// In a chat a task command gets the open task.
	h.key("ctrl+p")
	h.key("diff")
	h.key("enter")
	h.until("> /diff")
	h.key("enter")
	h.until("│ ran: diff 1")
	h.key("ctrl+p")
	h.key("attention")
	h.key("enter")
	h.until("Nothing needs you.")
}

func TestFuzzy(t *testing.T) {
	for _, c := range []struct {
		query, text string
		ok          bool
	}{
		{"", "anything", true}, {"rl", "/repo list", true}, {"RL", "/repo list", true},
		{"lr", "/repo list", false}, {"tsk", "/task list", true}, {"x", "/task list", false},
	} {
		if _, ok := fuzzy(c.query, c.text); ok != c.ok {
			t.Errorf("fuzzy(%q, %q) = %v, want %v", c.query, c.text, ok, c.ok)
		}
	}
	// Word starts and runs beat scattered letters.
	start, _ := fuzzy("tl", "/task list")
	scattered, _ := fuzzy("tl", "/attempt all")
	if start <= scattered {
		t.Errorf("word starts %d <= scattered %d", start, scattered)
	}
}

type recorder struct{ lines []transcript.Line }

func (r *recorder) update(*app, tea.Msg) tea.Cmd { return nil }
func (r *recorder) view(*app, int, int) string   { return "" }
func (r *recorder) output(line transcript.Line)  { r.lines = append(r.lines, line) }

// TestPaletteShowsCommandOutputBeneathIt: a "/" command started before the
// palette opened keeps printing to its screen, failures included.
func TestPaletteShowsCommandOutputBeneathIt(t *testing.T) {
	under := &recorder{}
	newPalette(under).output(transcript.Line{Kind: transcript.Bad, Text: "✗ failed"})
	if len(under.lines) != 1 || under.lines[0].Text != "✗ failed" {
		t.Fatalf("output beneath the palette: %v", under.lines)
	}
}

// "/switch <provider>" moves the tab's task to another provider: a new chat
// before there is a conversation, then a fork that continues it. The tab
// keeps the transcript shown, with a note.
func TestSwitchProvider(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	calls(t, c,
		[2]any{"project.add", map[string]string{"path": repo}},
		[2]any{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		[2]any{"task.start", map[string]int64{"id": 1}},
	)
	h := start(t, dir, repo)
	h.until("Fix · idle")
	h.typeLine("/switch")
	h.until("✗ usage: /switch <provider>")
	h.typeLine("/switch claude")
	h.until("│ ran: chat new 1 --provider claude")
	h.until("⇄ switched to claude")

	h.typeLine("hello")
	h.until("✓ turn completed")
	h.typeLine("/switch ollama")
	h.until("│ ran: chat fork 1 --provider ollama")
	h.until("⇄ switched to ollama")
	if v := h.view(); !strings.Contains(v, "› hello") {
		t.Fatalf("the transcript did not stay:\n%s", v)
	}

	h.key("ctrl+t")
	h.typeLine("/switch claude")
	h.until("✗ open a task's tab to switch its provider")
}
