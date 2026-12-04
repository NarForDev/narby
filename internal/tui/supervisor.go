package tui

import (
	"context"
	"encoding/json"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/NarForDev/narby/internal/config"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
)

const callTimeout = 30 * time.Second

// slowCalls may run a repository's setup or cleanup script, which can take
// up to config.MaxLifecycleTime, besides git.
var slowCalls = map[string]bool{"task.start": true, "workspace.remove": true}

const slowCallTimeout = config.MaxLifecycleTime + 5*time.Minute

// launch starts a supervisor when none answers. Tests replace it: launching
// re-runs the current executable, which in a test is the test binary.
var launch = supervisor.Launch

// client reaches the supervisor, starting it if needed. Each call uses its
// own connection, as the CLI does.
type client struct {
	version, dir string // dir is the supervisor's state directory
}

func (c client) connect(ctx context.Context) (*ipc.Client, error) {
	return supervisor.Connect(ctx, c.dir, c.version, func() error { return launch(c.dir) })
}

func (c client) call(method string, params, out any) error {
	timeout := callTimeout
	if slowCalls[method] {
		timeout = slowCallTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	conn, err := c.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Call(ctx, method, params, out)
}

// do runs a call in the background and reports it as done(err).
func (c client) do(method string, params, out any, done func(error) tea.Msg) tea.Cmd {
	return func() tea.Msg { return done(c.call(method, params, out)) }
}

// follow streams the task's events after sequence after (all of them if
// after is 0) until its running turn ends or ctx is cancelled.
func (c client) follow(ctx context.Context, task, after int64, onEvent func(store.Event)) error {
	connectCtx, cancel := context.WithTimeout(ctx, callTimeout)
	conn, err := c.connect(connectCtx)
	cancel()
	if err != nil {
		return err
	}
	defer conn.Close()
	params := map[string]any{"task": task, "after": after, "all": after == 0}
	return conn.Stream(ctx, "session.follow", params, func(raw json.RawMessage) error {
		var e store.Event
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		onEvent(e)
		return nil
	})
}

// refreshMsg is the latest tasks, pending approvals and attention state,
// polled while open.
type refreshMsg struct {
	tasks     []supervisor.TaskView
	approvals []store.Approval
	attention []store.Attention
	err       error
	polled    bool // from the poll, which this re-arms; other refreshes do not
}

func (c client) refresh() tea.Msg {
	var r refreshMsg
	if r.err = c.call("task.list", nil, &r.tasks); r.err == nil {
		if r.err = c.call("approval.list", nil, &r.approvals); r.err == nil {
			r.err = c.call("attention.list", nil, &r.attention)
		}
	}
	return r
}

// poll is the refresh that keeps polling: exactly one runs at a time.
func (c client) poll() tea.Msg {
	r := c.refresh().(refreshMsg)
	r.polled = true
	return r
}

// see marks the task's latest ended turn as seen, then refreshes.
func (c client) see(task int64) tea.Cmd {
	return func() tea.Msg {
		if err := c.call("attention.seen", map[string]int64{"task": task}, nil); err != nil {
			return refreshMsg{err: err}
		}
		return c.refresh()
	}
}
