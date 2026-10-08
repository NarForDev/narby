package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/ipc"
	"github.com/NarForDev/suki/internal/store"
	"github.com/NarForDev/suki/internal/supervisor"
)

type turnStarted struct {
	TurnID int64 `json:"turn_id"`
	After  int64 `json:"after"`
}

func chatCommand(version string) *cobra.Command {
	var detach, asJSON bool
	cmd := &cobra.Command{
		Use:   "chat <task-id> [message]",
		Short: "Send a message to the task's Codex agent and follow its work",
		Long: "Send a message to the task's Codex agent, which works in the task's worktree, and\n" +
			"follow its work until the turn ends. Without a message, show the latest turn and\n" +
			"follow it if it is still running. In a terminal, approval requests are asked inline;\n" +
			"otherwise answer them with `suki approve` or `suki deny`. Closing the chat does not\n" +
			"stop the agent. With --json, writes one event per line.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			task, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			var after int64 // 0: from the start of the latest turn
			if len(args) == 2 {
				var started turnStarted
				if err := callSupervisor(cmd, version, quickTimeout, "turn.start", map[string]any{"task": task, "text": args[1]}, &started); err != nil {
					return err
				}
				if detach {
					if asJSON {
						return writeJSON(cmd.OutOrStdout(), started)
					}
					_, err := fmt.Fprintf(cmd.OutOrStdout(), "Turn %d started on task %d. Follow it with `suki chat %d`.\n", started.TurnID, task, task)
					return err
				}
				after = started.After
			} else if detach {
				return errors.New("--detach needs a message")
			}
			r := &renderer{
				cmd: cmd, version: version, out: cmd.OutOrStdout(), json: asJSON,
				interactive: !asJSON && isTerminal(cmd.InOrStdin()) && isTerminal(cmd.OutOrStdout()),
				in:          bufio.NewReader(cmd.InOrStdin()), printed: map[string]string{},
			}
			return r.follow(task, after)
		},
	}
	cmd.Flags().BoolVar(&detach, "detach", false, "Send the message and return without following")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write one JSON event per line")
	return cmd
}

// streamSupervisor calls a streaming method, passing each event to onEvent.
func streamSupervisor(cmd *cobra.Command, version, method string, params any, onEvent func(json.RawMessage) error) error {
	dir, err := supervisor.DefaultDir()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), quickTimeout)
	defer cancel()
	client, err := supervisor.Connect(ctx, dir, version, func() error { return supervisor.Launch(dir) })
	if err != nil {
		return err
	}
	defer client.Close()
	return client.Stream(cmd.Context(), method, params, onEvent)
}

type renderer struct {
	cmd         *cobra.Command
	version     string
	out         io.Writer
	json        bool
	interactive bool
	in          *bufio.Reader
	printed     map[string]string // message text already shown from deltas, by item
	midLine     bool              // the last output did not end a line
	outcome     string            // how the last turn shown ended
	failure     string
}

func (r *renderer) follow(task, after int64) error {
	for attempt := 1; ; attempt++ {
		err := streamSupervisor(r.cmd, r.version, "session.follow", map[string]int64{"task": task, "after": after}, func(raw json.RawMessage) error {
			var e store.Event
			if err := json.Unmarshal(raw, &e); err != nil {
				return err
			}
			if e.Seq > 0 {
				after = e.Seq
			}
			return r.render(e)
		})
		var ipcErr *ipc.Error
		if errors.As(err, &ipcErr) && ipcErr.Code == "lagged" && attempt < 5 {
			continue // catch up from the last stored event
		}
		if err != nil {
			return err
		}
		if r.outcome == "failed" || r.outcome == "lost" {
			return fmt.Errorf("the turn %s: %s", r.outcome, r.failure)
		}
		return nil
	}
}

type eventData struct {
	Prompt     string `json:"prompt"`
	Text       string `json:"text"`
	ItemID     string `json:"item_id"`
	ItemType   string `json:"item_type"`
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	Status     string `json:"status"`
	ExitCode   *int   `json:"exit_code"`
	DurationMs *int64 `json:"duration_ms"`
	Output     string `json:"output"`
	Changes    []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	} `json:"changes"`
	ApprovalID int64  `json:"approval_id"`
	Kind       string `json:"kind"`
	Detail     string `json:"detail"`
	Reason     string `json:"reason"`
	Diff       string `json:"diff"`
	State      string `json:"state"`
	Error      string `json:"error"`
	Message    string `json:"message"`
}

func (r *renderer) render(e store.Event) error {
	if r.json {
		return json.NewEncoder(r.out).Encode(e)
	}
	var d eventData
	if err := json.Unmarshal(e.Data, &d); err != nil {
		return err
	}
	switch e.Type {
	case "turn.started":
		r.line("› %s", d.Prompt)
	case "delta":
		text := clean(d.Text)
		r.printed[d.ItemID] += text
		if text != "" {
			fmt.Fprint(r.out, text)
			r.midLine = !strings.HasSuffix(text, "\n")
		}
	case "message":
		text := clean(d.Text)
		if shown, ok := r.printed[d.ItemID]; ok && strings.HasPrefix(text, shown) {
			text = text[len(shown):]
		} else if ok {
			r.endLine() // what streamed differs from the final text: show it whole
		}
		if text != "" {
			fmt.Fprint(r.out, text)
			r.midLine = !strings.HasSuffix(text, "\n")
		}
		r.endLine()
	case "reasoning":
		r.line("· %s", d.Text)
	case "command.started":
		r.line("$ %s", d.Command)
	case "command":
		r.command(d)
	case "file_change":
		for _, c := range d.Changes {
			r.line("  %s %s (%s)", map[bool]string{true: "✎", false: "✗ not changed:"}[d.Status == "completed"], c.Path, c.Kind)
		}
	case "item":
		r.line("  %s %s", d.ItemType, d.Detail)
	case "notice":
		r.line("! %s", d.Text)
	case "error":
		r.line("! %s", d.Message)
	case "approval":
		return r.approval(d)
	case "approval.decided":
		r.line("  approval %d %s", d.ApprovalID, d.State)
	case "turn.completed":
		r.outcome, r.failure = d.State, d.Error
		switch d.State {
		case "completed":
			r.line("✓ turn completed")
		case "interrupted":
			r.line("■ turn interrupted")
		default:
			r.line("✗ turn %s: %s", d.State, d.Error)
		}
	}
	return nil
}

func (r *renderer) command(d eventData) {
	switch {
	case d.Status == "declined":
		r.line("  declined")
		return
	case d.ExitCode != nil:
		took := ""
		if d.DurationMs != nil {
			took = fmt.Sprintf(" in %s", (time.Duration(*d.DurationMs) * time.Millisecond).Round(time.Millisecond))
		}
		r.line("  exit %d%s", *d.ExitCode, took)
	default:
		r.line("  %s", d.Status)
	}
	lines := strings.Split(strings.TrimRight(d.Output, "\n"), "\n")
	if len(lines) > 10 {
		lines = append([]string{"…"}, lines[len(lines)-10:]...)
	}
	for _, l := range lines {
		if l != "" {
			r.line("  │ %s", l)
		}
	}
}

func (r *renderer) approval(d eventData) error {
	if d.Kind == "command" {
		r.line("? Codex asks to run: %s", d.Detail)
		r.line("  in %s", d.Cwd)
	} else {
		r.line("? Codex asks to change: %s", d.Detail)
	}
	if d.Reason != "" {
		r.line("  because: %s", d.Reason)
	}
	if d.Diff != "" {
		lines := strings.Split(strings.TrimRight(d.Diff, "\n"), "\n")
		if len(lines) > 40 {
			lines = append(lines[:40], fmt.Sprintf("… %d more lines", len(lines)-40))
		}
		for _, l := range lines {
			r.line("  │ %s", l)
		}
	}
	// History replays approvals that were already answered; ask only about
	// one still pending.
	var pending []store.Approval
	if err := callSupervisor(r.cmd, r.version, quickTimeout, "approval.list", nil, &pending); err != nil {
		return err
	}
	stillPending := false
	for _, a := range pending {
		stillPending = stillPending || a.ID == d.ApprovalID
	}
	if !stillPending {
		return nil
	}
	if !r.interactive {
		r.line("  Answer with `suki approve %d` or `suki deny %d`.", d.ApprovalID, d.ApprovalID)
		return nil
	}
	for {
		fmt.Fprint(r.out, "  Allow? [y]es / [n]o / [c]ancel the turn: ")
		answer, err := r.in.ReadString('\n')
		if err != nil {
			r.line("")
			r.line("  Answer with `suki approve %d` or `suki deny %d`.", d.ApprovalID, d.ApprovalID)
			return nil
		}
		decision := map[string]string{"y": "accept", "yes": "accept", "n": "decline", "no": "decline", "c": "cancel", "cancel": "cancel"}[strings.ToLower(strings.TrimSpace(answer))]
		if decision == "" {
			continue
		}
		err = callSupervisor(r.cmd, r.version, quickTimeout, "approval.decide", map[string]any{"id": d.ApprovalID, "decision": decision}, nil)
		var ipcErr *ipc.Error
		if errors.As(err, &ipcErr) && ipcErr.Code == "conflict" {
			r.line("  %s", ipcErr.Message) // answered elsewhere, or the turn ended
			return nil
		}
		return err
	}
}

func (r *renderer) endLine() {
	if r.midLine {
		fmt.Fprintln(r.out)
		r.midLine = false
	}
}

// line prints one line of agent-provided text, cleaned of control sequences.
func (r *renderer) line(format string, args ...any) {
	r.endLine()
	fmt.Fprintln(r.out, clean(fmt.Sprintf(format, args...)))
}

var escapeSequence = regexp.MustCompile(`\x1b(\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|.)`)

// clean removes terminal escape sequences and control characters (except
// newline and tab) from text the agent produced, so it cannot move the
// cursor, change colours or rename the window. Bidirectional formatting
// characters, which can make text display in a different order than it
// reads (CVE-2021-42574), are shown as <U+XXXX>.
func clean(s string) string {
	s = escapeSequence.ReplaceAllString(s, "")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			continue
		case r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
			fmt.Fprintf(&b, "<U+%04X>", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func newApproval() any { return &store.Approval{} }

// turnCommands stop a running turn and answer its approval requests.
func turnCommands(version string) []*cobra.Command {
	var cancelTurn bool
	decide := func(decision func() string) func([]string) (any, error) {
		return func(args []string) (any, error) {
			id, err := parseID("approval", args[0])
			return map[string]any{"id": id, "decision": decision()}, err
		}
	}
	return []*cobra.Command{
		command{
			use: "stop <task-id>", short: "Stop the task's running agent turn", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "turn.stop", result: func() any { return &supervisor.Stopped{} },
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]int64{"task": id}, err
			},
			print: func(w io.Writer, r any) error {
				s := r.(*supervisor.Stopped)
				if s.State != "interrupted" {
					_, err := fmt.Fprintf(w, "Task %d's turn had already ended (%s).\n", s.Task, s.State)
					return err
				}
				_, err := fmt.Fprintf(w, "Stopped task %d's turn.\n", s.Task)
				return err
			},
		}.build(version),
		command{
			use: "approvals", short: "List approval requests waiting for an answer", args: cobra.NoArgs,
			timeout: quickTimeout, method: "approval.list", result: func() any { return &[]store.Approval{} },
			params: func([]string) (any, error) { return nil, nil },
			print: func(w io.Writer, r any) error {
				approvals := *r.(*[]store.Approval)
				if len(approvals) == 0 {
					_, err := fmt.Fprintln(w, "No approvals are waiting.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "ID\tTASK\tKIND\tREQUEST\tWAITING")
				for _, a := range approvals {
					detail := clean(a.Detail)
					if len(detail) > 60 {
						detail = detail[:57] + "..."
					}
					fmt.Fprintf(t, "%d\t%d %s\t%s\t%s\t%s\n", a.ID, a.TaskID, clean(a.TaskTitle), a.Kind, detail, time.Since(a.CreatedAt).Round(time.Second))
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "approve <approval-id>", short: "Allow what the agent asked to do", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "approval.decide", result: newApproval,
			params: decide(func() string { return "accept" }),
			print: printLine("Approved %d: %s", func(r any) []any {
				a := r.(*store.Approval)
				return []any{a.ID, clean(a.Detail)}
			}),
		}.build(version),
		command{
			use: "deny <approval-id>", short: "Refuse what the agent asked; it continues without it", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "approval.decide", result: newApproval,
			flags: func(cmd *cobra.Command) {
				cmd.Flags().BoolVar(&cancelTurn, "cancel-turn", false, "Also end the agent's turn")
			},
			params: decide(func() string {
				if cancelTurn {
					return "cancel"
				}
				return "decline"
			}),
			print: printLine("Denied %d (%s): %s", func(r any) []any {
				a := r.(*store.Approval)
				return []any{a.ID, a.State, clean(a.Detail)}
			}),
		}.build(version),
	}
}
