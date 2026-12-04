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

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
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
	dir, err := os.MkdirTemp("", "narby") // short: socket paths have a length limit
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		// No real Claude Code, Ollama or gh: only the fake Codex answers.
		done <- supervisor.Run(ctx, supervisor.Config{Dir: dir, Version: "test", Codex: codextest.Command(t, codextest.Options{}),
			Claude: []string{"narby-no-such-claude"}, Ollama: "http://127.0.0.1:1", GH: "narby-no-such-gh"})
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
	h.until("narby/1-fix-login")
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
		{[]string{"review", "agent"}, []string{"review", "agent", "7"}},
		{[]string{"pr", "merge", "--squash"}, []string{"pr", "merge", "7", "--squash"}},
		{[]string{"todo", "done", "3"}, []string{"todo", "done", "3"}},            // a todo id: give the task too
		{[]string{"plan", "approve", "3"}, []string{"plan", "approve", "7", "3"}}, // a plan id
		{[]string{"plan", "approve", "2", "3"}, []string{"plan", "approve", "2", "3"}},
		{[]string{"steer", "42"}, []string{"steer", "7", "42"}}, // a message
		{[]string{"steer", "2", "42"}, []string{"steer", "2", "42"}},
		{[]string{"task", "note", "3 files left"}, []string{"task", "note", "7", "3 files left"}},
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
	h.until("idle · codex · narby/1-fix · now · ✗ 0/1 checks") // the dashboard row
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
	task := supervisor.TaskView{Task: store.Task{ID: 1, UpdatedAt: now}, Workspace: &store.Workspace{Branch: "narby/1-x"}}
	if got := ansi.Strip(a.details(task, now)); got != "claude · narby/1-x · 3h ago · ✓ 2/2 checks" {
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

func TestChatShowsLiveSteps(t *testing.T) {
	a := newApp(Options{Version: "test", StateDir: t.TempDir()})
	c := newChat(1)
	ev := func(typ string, data any) {
		raw, _ := json.Marshal(data)
		c.event(store.Event{TaskID: 1, Type: typ, At: time.Now(), Data: raw})
	}
	view := func() string { return ansi.Strip(c.view(a, 100, 40)) }

	ev("turn.started", map[string]string{"prompt": "go", "provider": "codex"})
	if v := view(); !strings.Contains(v, "working · ") {
		t.Fatalf("no activity line:\n%s", v)
	}
	ev("reasoning.delta", map[string]string{"text": "Reading the handler\nPlann"})
	if v := view(); !strings.Contains(v, "· Plann") || strings.Contains(v, "Reading the handler") || !strings.Contains(v, "thinking · ") {
		t.Fatalf("live thinking is not its latest line:\n%s", v)
	}
	ev("reasoning", map[string]string{"text": "Reading the handler\nPlanning"})
	ev("command.started", map[string]string{"command": "go test"})
	ev("output.delta", map[string]string{"text": "1\n2\n3\n4\n5\n6\n7\n"})
	v := view()
	if !strings.Contains(v, "· Reading the handler  (Ctrl+R)") || strings.Contains(v, "Planning") {
		t.Fatalf("finished reasoning is not one line:\n%s", v)
	}
	if !strings.Contains(v, "│ … +2 lines") || !strings.Contains(v, "│ 3") || !strings.Contains(v, "│ 7") ||
		strings.Contains(v, "│ 1") || strings.Contains(v, "│ 2") || !strings.Contains(v, "running a command · ") {
		t.Fatalf("live output:\n%s", v)
	}
	ev("command", map[string]any{"command": "go test", "status": "completed", "exit_code": 0, "output": "7\n"})
	if v := view(); strings.Contains(v, "running a command") || strings.Contains(v, "+2 lines") {
		t.Fatalf("command still live:\n%s", v)
	}
	ev("turn.completed", map[string]string{"state": "completed"})
	if v := view(); strings.Contains(v, "working · ") || !strings.Contains(v, "✓ turn completed") {
		t.Fatalf("turn still shown running:\n%s", v)
	}
}

func TestReasoningCollapsesUntilCtrlR(t *testing.T) {
	a := newApp(Options{Version: "test", StateDir: t.TempDir()})
	c := newChat(1)
	raw, _ := json.Marshal(map[string]string{"text": "First thought\nSecond thought"})
	c.event(store.Event{TaskID: 1, Seq: 1, Type: "reasoning", At: time.Now(), Data: raw})
	view := func() string { return ansi.Strip(c.view(a, 100, 40)) }
	ctrlR := tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}

	if v := view(); !strings.Contains(v, "· First thought  (Ctrl+R)") || strings.Contains(v, "Second thought") {
		t.Fatalf("collapsed:\n%s", v)
	}
	c.key(a, ctrlR)
	if v := view(); !strings.Contains(v, "Second thought") || strings.Contains(v, "(Ctrl+R)") {
		t.Fatalf("expanded:\n%s", v)
	}
	c.key(a, ctrlR)
	if v := view(); strings.Contains(v, "Second thought") {
		t.Fatalf("collapsed again:\n%s", v)
	}
}

// liveChat is a chat fed events directly, without a supervisor.
func liveChat(t *testing.T, id int64) (*app, *chat, func(typ string, data any)) {
	a := newApp(Options{Version: "test", StateDir: t.TempDir()})
	c := newChat(id)
	return a, c, func(typ string, data any) {
		raw, _ := json.Marshal(data)
		c.event(store.Event{TaskID: id, Type: typ, At: time.Now(), Data: raw})
	}
}

func press(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Text: string(r)} }

// An approval that arrives while the user types does not take their keys:
// "y" stays text until the input is emptied and Tab moves to the approval.
func TestApprovalWaitsWhileTyping(t *testing.T) {
	a, c, ev := liveChat(t, 1)
	view := func() string { return ansi.Strip(c.view(a, 100, 40)) }
	ev("turn.started", map[string]string{"prompt": "go", "provider": "codex"})
	c.key(a, press('h'))
	ev("approval", map[string]any{"approval_id": 4, "kind": "command", "detail": "rm -rf build"})
	c.key(a, press('y'))
	if c.input.Value() != "hy" || c.asking || c.approval == nil {
		t.Fatalf("input %q, asking %v, approval %v", c.input.Value(), c.asking, c.approval)
	}
	if v := view(); !strings.Contains(v, "empty the input, then Tab to answer") {
		t.Fatalf("no hint:\n%s", v)
	}
	c.input.SetValue("")
	if v := view(); !strings.Contains(v, "Tab to answer") {
		t.Fatalf("no hint once empty:\n%s", v)
	}
	c.key(a, tea.KeyPressMsg{Code: tea.KeyTab})
	if !c.asking || !strings.Contains(view(), "y accept · n decline") {
		t.Fatalf("Tab did not move to the approval:\n%s", view())
	}
	if cmd := c.key(a, press('y')); cmd == nil || c.asking || c.input.Value() != "" {
		t.Fatalf("y did not answer: cmd %v, asking %v, input %q", cmd != nil, c.asking, c.input.Value())
	}

	// With nothing typed, the approval has the keys at once.
	_, c, ev = liveChat(t, 1)
	ev("approval", map[string]any{"approval_id": 5, "kind": "command", "detail": "ls"})
	if !c.asking {
		t.Fatal("an approval with an empty input does not have the keys")
	}
}

// Command output is kept bounded: carriage returns rewrite their line, a line
// without newlines is cut to the last liveBytes, and lines shown are cut to
// the width.
func TestLiveOutputIsBounded(t *testing.T) {
	a, c, ev := liveChat(t, 1)
	ev("turn.started", map[string]string{"prompt": "go", "provider": "codex"})
	ev("command.started", map[string]string{"item_id": "a", "command": "make"})
	ev("output.delta", map[string]string{"item_id": "a", "text": "building\n"})
	for i := range 2000 {
		ev("output.delta", map[string]string{"item_id": "a", "text": fmt.Sprintf("\r%3d%%", i%100)})
	}
	o := c.outputOf("a")
	if strings.Contains(o.text, "\r") || o.text != "building\n 99%" || o.lines != 1 {
		t.Fatalf("progress output: %q, %d lines", o.text, o.lines)
	}
	for range 2000 {
		ev("output.delta", map[string]string{"item_id": "a", "text": strings.Repeat("x", 100)})
	}
	if len(o.text) > liveBytes+len("…") {
		t.Fatalf("output kept %d bytes", len(o.text))
	}
	v := ansi.Strip(c.view(a, 60, 40))
	for _, l := range strings.Split(v, "\n") {
		if ansi.StringWidth(l) > 60 {
			t.Fatalf("line wider than 60: %q", l)
		}
	}
	if !strings.Contains(v, "  │ …xxx") {
		t.Fatalf("cut line:\n%s", v)
	}

	// A line ending split between \r and \n is one line ending.
	ev("output.delta", map[string]string{"item_id": "a", "text": "\nok\r"})
	ev("output.delta", map[string]string{"item_id": "a", "text": "\nnext"})
	if !strings.HasSuffix(o.text, "\nok\nnext") {
		t.Fatalf("split CRLF: %q", o.text)
	}
}

// An escape sequence split between chunks is removed whole, not shown in part.
func TestSplitEscapeSequences(t *testing.T) {
	_, c, ev := liveChat(t, 1)
	ev("turn.started", map[string]string{"prompt": "go", "provider": "codex"})
	ev("command.started", map[string]string{"item_id": "a", "command": "go test"})
	ev("output.delta", map[string]string{"item_id": "a", "text": "ok \x1b[3"})
	ev("output.delta", map[string]string{"item_id": "a", "text": "2mPASS\x1b]0;ti"})
	ev("output.delta", map[string]string{"item_id": "a", "text": "tle\x07\n"})
	ev("reasoning.delta", map[string]string{"text": "think \x1b"})
	ev("reasoning.delta", map[string]string{"text": "[1mhard"})
	ev("delta", map[string]string{"text": "reply \x1b[0"})
	ev("delta", map[string]string{"text": ";1mdone"})
	if o := c.outputOf("a"); o.text != "ok PASS\n" {
		t.Fatalf("output: %q", o.text)
	}
	if c.thinking != "think hard" || c.live != "reply done" {
		t.Fatalf("thinking %q, reply %q", c.thinking, c.live)
	}
}

// Commands running at once keep their own output: one ending leaves the
// other's.
func TestParallelCommandsKeepTheirOutput(t *testing.T) {
	a, c, ev := liveChat(t, 1)
	ev("turn.started", map[string]string{"prompt": "go", "provider": "codex"})
	ev("command.started", map[string]string{"item_id": "a", "command": "make a"})
	ev("command.started", map[string]string{"item_id": "b", "command": "make b"})
	ev("output.delta", map[string]string{"item_id": "a", "text": "from a\n"})
	ev("output.delta", map[string]string{"item_id": "b", "text": "from b\n"})
	ev("command", map[string]any{"item_id": "a", "command": "make a", "status": "completed", "exit_code": 0})
	v := ansi.Strip(c.view(a, 100, 40))
	if !strings.Contains(v, "│ from b") || strings.Contains(v, "│ from a") || !strings.Contains(v, "running a command · ") {
		t.Fatalf("after a ended:\n%s", v)
	}
}

// The live reasoning line marks the earlier lines it hides, and a narrow
// width never overflows.
func TestLiveReasoningMarksHiddenLines(t *testing.T) {
	a, c, ev := liveChat(t, 1)
	ev("turn.started", map[string]string{"prompt": "go", "provider": "codex"})
	ev("reasoning.delta", map[string]string{"text": "first\nsecond"})
	if v := ansi.Strip(c.view(a, 100, 40)); !strings.Contains(v, "· second  (Ctrl+R)") || strings.Contains(v, "first") {
		t.Fatalf("live reasoning:\n%s", v)
	}
	for width := 1; width <= 14; width++ {
		if got := oneLine("· a long line of reasoning", true, width); ansi.StringWidth(got) > width {
			t.Errorf("oneLine at width %d: %q", width, got)
		}
	}
}

// A follow that ends while the chat still shows a running turn re-syncs: a
// clean end means no turn runs; after an error the next refresh follows again.
func TestFollowEndResyncsTheTurn(t *testing.T) {
	a, c, ev := liveChat(t, 1)
	ev("turn.started", map[string]string{"prompt": "go", "provider": "codex"})
	ev("reasoning.delta", map[string]string{"text": "partial"})
	c.following, c.gen = true, 7

	c.update(a, followDoneMsg{gen: 7, err: &ipc.Error{Code: "lagged"}})
	if c.thinking != "" || !c.following {
		t.Fatalf("lagged: thinking %q, following %v", c.thinking, c.following)
	}
	c.stop()

	c.following, c.gen = true, 8
	c.update(a, followDoneMsg{gen: 8, err: errors.New("connection reset")})
	if !c.running || c.following {
		t.Fatalf("after an error: running %v, following %v", c.running, c.following)
	}
	a.tasks = []supervisor.TaskView{{Task: store.Task{ID: 1}}} // the task no longer runs
	if cmd := c.update(a, refreshMsg{}); cmd == nil || !c.following {
		t.Fatal("the refresh did not follow again")
	}
	c.stop()

	c.update(a, followDoneMsg{gen: c.gen, err: nil})
	if c.running {
		t.Fatal("a clean end left the turn running")
	}
}

// Only Codex can be steered: for other agents Enter queues, and the hints say so.
func TestEnterQueuesForAgentsThatCannotSteer(t *testing.T) {
	for provider, want := range map[string]string{"codex": "Enter steer · Tab queue · Esc stop", "claude": "Enter queue · Esc stop", "ollama": "Enter queue · Esc stop"} {
		a, c, ev := liveChat(t, 1)
		ev("turn.started", map[string]string{"prompt": "go", "provider": provider})
		if c.steers() != (provider == "codex") {
			t.Errorf("%s: steers %v", provider, c.steers())
		}
		if v := ansi.Strip(c.view(a, 100, 40)); !strings.Contains(v, want) {
			t.Errorf("%s: hints do not say %q:\n%s", provider, want, v)
		}
	}
}

// Esc cancels a running "/" command only in the tab it was typed in.
func TestEscCancelsOnlyThisTabsCommand(t *testing.T) {
	a := newApp(Options{Version: "test", StateDir: t.TempDir(), Exec: func(context.Context, []string, io.Writer) error { return nil }})
	a.tabs.list = append(a.tabs.list, newChat(2))
	first, second := a.tabs.list[0], a.tabs.list[1]
	if a.command("/repo list", 0) == nil {
		t.Fatal("the command did not run")
	}
	a.tabs.active = 1
	second.key(a, tea.KeyPressMsg{Code: tea.KeyEscape})
	if a.cmdCancel == nil || slices.ContainsFunc(second.lines, func(l transcript.Line) bool { return l.Text == "■ cancelled" }) {
		t.Fatal("Esc in another tab cancelled the command")
	}
	a.tabs.active = 0
	first.key(a, tea.KeyPressMsg{Code: tea.KeyEscape})
	if a.cmdCancel != nil || first.lines[len(first.lines)-1].Text != "■ cancelled" {
		t.Fatalf("Esc in its tab did not cancel it: %v", first.lines)
	}
}

// A command reading standard input ("-") is refused: commands here get none.
func TestStdinCommandsAreRefused(t *testing.T) {
	ran := false
	a := newApp(Options{Version: "test", StateDir: t.TempDir(), Exec: func(context.Context, []string, io.Writer) error { ran = true; return nil }})
	if cmd := a.command("/pr reply 12 -", 7); cmd != nil || ran {
		t.Fatal("ran a command that reads standard input")
	}
	if l := a.tabs.focused().lines; !strings.Contains(l[len(l)-1].Text, "run narby pr reply 7 12 - in a terminal") {
		t.Fatalf("refusal: %v", l)
	}
	if readsStdin([]string{"check", "add", "1", "t", "--", "cat", "-"}) {
		t.Fatal("a - after -- is the check's own argument")
	}
}

// After "/task archive" succeeds, the archived task's tab closes: the task is
// no longer listed, so its tab would be blank.
func TestArchiveClosesTheTab(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := twoTasks(t, dir, repo)
	h := start(t, dir, repo)
	h.until("Docs · idle")
	h.typeLine("/chat 1")
	h.until("[#1 Fix]")
	calls(t, c, [2]any{"task.archive", map[string]int64{"id": 1}}) // what the CLI command does
	h.typeLine("/task archive")
	h.until("Task 1 archived; its tab closed.")
	if v := h.view(); strings.Contains(v, "#1 Fix") || !strings.Contains(v, "Docs · idle") {
		t.Fatalf("the tab stayed:\n%s", v)
	}
}

func TestErrorsAreCleaned(t *testing.T) {
	if got := errLine(errors.New("bad \x1b[31mred\x1b[0m")).Text; got != "✗ bad red" {
		t.Fatalf("errLine: %q", got)
	}
}
