package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/supervisor"
)

// calls makes supervisor calls in order, failing the test on an error.
func calls(t *testing.T, c client, steps ...[2]any) {
	t.Helper()
	for _, step := range steps {
		if err := c.call(step[0].(string), step[1], nil); err != nil {
			t.Fatalf("%s: %v", step[0], err)
		}
	}
}

// twoTasks registers repo and starts tasks 1 "Fix" and 2 "Docs" in it.
func twoTasks(t *testing.T, dir, repo string) client {
	c := client{version: "test", dir: dir}
	calls(t, c,
		[2]any{"project.add", map[string]string{"path": repo}},
		[2]any{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		[2]any{"task.start", map[string]int64{"id": 1}},
		[2]any{"task.create", map[string]any{"project": 1, "title": "Docs"}},
		[2]any{"task.start", map[string]int64{"id": 2}},
	)
	return c
}

// polls processes messages until n more polled refreshes have been handled.
func (h *harness) polls(n int) {
	h.t.Helper()
	deadline := time.After(20 * time.Second)
	for n > 0 {
		select {
		case msg := <-h.msgs:
			if r, ok := msg.(refreshMsg); ok && r.polled {
				n--
			}
			h.update(msg)
		case <-deadline:
			h.t.Fatalf("no refresh:\n%s", h.view())
		}
	}
}

// untilTrue processes messages until ok reports true.
func (h *harness) untilTrue(ok func() bool) {
	h.t.Helper()
	deadline := time.After(20 * time.Second)
	for !ok() {
		select {
		case msg := <-h.msgs:
			h.update(msg)
		case <-deadline:
			h.t.Fatalf("condition never held:\n%s", h.view())
		}
	}
}

// bar is the view's first line, the row of tabs.
func (h *harness) bar() string { return strings.SplitN(h.view(), "\n", 2)[0] }

func running(t *testing.T, c client, task int64) bool {
	t.Helper()
	var tasks []supervisor.TaskView
	if err := c.call("task.list", nil, &tasks); err != nil {
		t.Fatal(err)
	}
	for _, tv := range tasks {
		if tv.ID == task {
			return tv.Running
		}
	}
	t.Fatalf("no task %d", task)
	return false
}

func TestLaunchOpensTheRepositorysLatestTask(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := twoTasks(t, dir, repo)
	calls(t, c, [2]any{"plan.start", map[string]int64{"task": 2}})
	h := start(t, dir, repo)
	h.until("[#2 Docs] +")
	h.until("codex, its defaults · suki/2-docs · plan mode")
	h.polls(1)
	if bar := h.bar(); strings.Contains(bar, "#1") || strings.Contains(bar, "new") {
		t.Fatalf("only the latest task opens, without an empty tab: %q", bar)
	}
}

func TestTabBarKeepsTheFocusedTabInView(t *testing.T) {
	a := newApp(Options{})
	a.tabs.list = nil
	for id := int64(1); id <= 9; id++ {
		a.tasks = append(a.tasks, supervisor.TaskView{Task: store.Task{ID: id, Title: "A long task title here"}})
		a.tabs.list = append(a.tabs.list, newChat(id))
	}
	a.tabs.active = 4
	bar := ansi.Strip(a.tabs.bar(a, 80))
	for _, want := range []string{"‹ ", " more ›", "[#5 A long task title…]", " +"} {
		if !strings.Contains(bar, want) {
			t.Fatalf("bar lacks %q: %q", want, bar)
		}
	}
	if w := lipgloss.Width(bar); w > 80 {
		t.Fatalf("bar is %d wide: %q", w, bar)
	}
}

func TestEmptyTabNeedsNewToCreateATask(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	calls(t, c, [2]any{"project.add", map[string]string{"path": repo}})
	h := start(t, dir, repo)
	h.until(`Type /new "title" to start a task in`)
	h.until("[new] +")

	// A plain message creates nothing; it repeats the hint.
	h.typeLine("fix the login")
	if n := strings.Count(h.view(), `Type /new "title"`); n != 2 {
		t.Fatalf("hint shown %d times:\n%s", n, h.view())
	}
	var tasks []supervisor.TaskView
	if err := c.call("task.list", nil, &tasks); err != nil || len(tasks) != 0 {
		t.Fatalf("tasks after a plain message: %v %v", tasks, err)
	}

	h.typeLine(`/new "Fix" --bogus 1`)
	h.until("✗ /new does not take --bogus")
	h.typeLine("/new")
	h.until(`✗ usage: /new "title"`)

	h.typeLine(`/new "Fix login" --provider codex --criterion "tests pass"`)
	h.until("[#1 Fix login] +") // the empty tab became the task
	h.until("suki/1-fix-login")
	if err := c.call("task.list", nil, &tasks); err != nil || len(tasks) != 1 || tasks[0].State != "active" {
		t.Fatalf("tasks after /new: %+v %v", tasks, err)
	}
}

// TestTabsFollowRunningTasks: a task that starts a turn gets a tab of its
// own, marked live; a background tab's transcript is current when focused.
func TestTabsFollowRunningTasks(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := twoTasks(t, dir, repo)
	h := start(t, dir, repo)
	h.until("[#2 Docs] +")

	calls(t, c, [2]any{"turn.start", map[string]any{"task": 1, "text": "wait for me"}})
	h.until(" ● #1 Fix ")
	calls(t, c, [2]any{"turn.stop", map[string]int64{"task": 1}})
	h.untilGone("● #1 Fix")

	calls(t, c, [2]any{"turn.start", map[string]any{"task": 1, "text": "run the tests"}})
	h.until(" ? #1 Fix ") // an approval waits in the background
	h.until("1 waiting in other tasks")
	h.untilTrue(func() bool { // its tab's follow has it
		i := h.a.tabs.index(1)
		return i >= 0 && h.a.tabs.list[i].approval != nil
	})

	h.key("alt+2")
	v := h.view()
	for _, want := range []string{"› wait for me", "Working.", "■ turn interrupted", "› run the tests", "? approval waiting: go test ./..."} {
		if !strings.Contains(v, want) {
			t.Fatalf("background transcript lacks %q:\n%s", want, v)
		}
	}
	h.key("y")
	h.until("Tests pass.")
	h.until("[#1 Fix]")
}

func TestSwitchingAndClosingTabs(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := twoTasks(t, dir, repo)
	h := start(t, dir, repo)
	h.until("[#2 Docs] +")
	calls(t, c, [2]any{"turn.start", map[string]any{"task": 1, "text": "wait for me"}})
	h.until(" ● #1 Fix ")

	h.key("alt+2")
	h.until("#1 Fix · 0")
	h.key("alt+right") // wraps around
	h.until("#2 Docs · 0")
	h.key("alt+left")
	h.until("#1 Fix · 0")
	h.key("ctrl+pgdown")
	h.until("#2 Docs · 0")
	h.key("alt+9") // no such tab
	h.until("#2 Docs · 0")

	// Closing hides the tab; the agent keeps running, and the same turn does
	// not bring the tab back.
	h.key("alt+2")
	h.until("[● #1 Fix]")
	h.key("ctrl+w")
	h.until("[#2 Docs] +")
	if !running(t, c, 1) {
		t.Fatal("closing the tab stopped the turn")
	}
	h.polls(3)
	if strings.Contains(h.bar(), "#1") {
		t.Fatalf("closed tab came back for the same turn: %q", h.bar())
	}

	// It returns when the task newly needs the user.
	calls(t, c, [2]any{"turn.stop", map[string]int64{"task": 1}})
	h.polls(2)
	if strings.Contains(h.bar(), "#1") {
		t.Fatalf("an interrupted turn needs no one: %q", h.bar())
	}
	calls(t, c, [2]any{"turn.start", map[string]any{"task": 1, "text": "run the tests"}})
	h.until(" ? #1 Fix ")

	// Ctrl+T opens an empty tab; closing the last tab leaves an empty one.
	h.key("ctrl+t")
	h.until("[new]")
	h.key("ctrl+w")
	h.untilGone("[new]")
	h.key("ctrl+w")
	h.key("ctrl+w")
	h.until("[new] +")
}

func TestSessionsOverlayFocusesATab(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	twoTasks(t, dir, repo)
	h := start(t, dir, repo)
	h.until("[#2 Docs] +")

	h.key("ctrl+o")
	h.until("▸ #2")
	h.key("esc")
	h.untilGone("Sessions")
	h.typeLine("/sessions")
	h.until("▸ #2")
	h.key("ctrl+o")
	h.untilGone("Sessions")

	h.key("ctrl+o")
	h.until("▸ #2")
	h.key("down")
	h.key("enter")
	h.untilGone("Sessions")
	h.until(" #2 Docs  [#1 Fix] +")
	h.typeLine("/home")
	h.until("Sessions")
}

func TestSlashPopup(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	calls(t, c,
		[2]any{"project.add", map[string]string{"path": repo}},
		[2]any{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		[2]any{"task.start", map[string]int64{"id": 1}},
	)
	h := start(t, dir, repo)
	h.until("[#1 Fix]")

	// Curated commands first, then the rest.
	h.key("/")
	h.until("▸ /new")
	v := h.view()
	if !(strings.Index(v, "/new") < strings.Index(v, "/diff") && strings.Index(v, "/diff") < strings.Index(v, "/model")) {
		t.Fatalf("popup order:\n%s", v)
	}
	h.key("down")
	h.until("▸ /diff")
	h.key("up")
	h.until("▸ /new")

	// Typing filters; Tab completes into the input and the popup closes.
	h.key("rep")
	h.until("▸ /repo list")
	h.key("tab")
	h.untilGone("▸ /repo list")
	h.until("> /repo list")
	h.key("enter")
	h.until("│ ran: repo list")

	// Enter completes a partial command, and runs an exact one.
	h.key("/hel")
	h.until("▸ /help")
	h.key("enter")
	h.until("> /help")
	h.key("enter")
	h.until("Type a message to the agent")

	// Esc closes the popup and keeps the input.
	h.key("/di")
	h.until("▸ /diff")
	h.key("esc")
	h.untilGone("▸ /diff")
	h.until("> /di")
	h.key("enter")
	h.until("│ ran: di")

	// The popup never covers the tabs.
	h.update(tea.WindowSizeMsg{Width: 100, Height: 12})
	h.key("/")
	h.until("▸ /new")
	if bar := h.bar(); !strings.HasPrefix(bar, "[#1 Fix]") {
		t.Fatalf("popup over the tabs: %q", bar)
	}
	h.key("esc")
	h.key("enter") // "/" alone is /help
	h.update(tea.WindowSizeMsg{Width: 100, Height: 40})

	// Without the popup, Tab queues a message during a turn, but not a "/"
	// line whose popup Esc closed.
	h.typeLine("wait for me")
	h.until("Working.")
	h.key("/di")
	h.key("esc")
	h.key("tab")
	h.until("> /di")
	h.key("enter")
	h.until("│ ran: di")
	h.key("later")
	h.key("tab")
	h.until("⧗ 1 queued for after this turn")
}
