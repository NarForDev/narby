package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func chatCommand(version string) *cobra.Command {
	var detach, asJSON, queue, partial bool
	var chat int64
	var prompt promptFlags
	cmd := &cobra.Command{
		Use:   "chat <task-id> [message]",
		Short: "Send a message to the task's agent and follow its work",
		Long: "Send a message to the task's agent, which works in the task's worktree, and\n" +
			"follow its work until the turn ends. Without a message, show the latest turn and\n" +
			"follow it if it is still running. In a terminal, approval requests are asked inline;\n" +
			"otherwise answer them with `narby approve` or `narby deny`. Closing the chat does not\n" +
			"stop the agent. With --json, writes one event per line.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			task, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			if partial && !asJSON {
				return usage(errors.New("--partial needs --json"))
			}
			if partial && (detach || queue) {
				return usage(errors.New("--partial cannot be combined with --detach or --queue"))
			}
			text, send, err := prompt.message(cmd, version, task, args[1:])
			if err != nil {
				return err
			}
			var after int64 // 0: from the start of the latest turn
			if send {
				var started supervisor.TurnStart
				if err := callSupervisor(cmd, version, quickTimeout, "turn.start", map[string]any{"task": task, "text": text, "queue": queue, "chat": chat}, &started); err != nil {
					return err
				}
				if started.Queued != nil {
					if asJSON {
						return writeJSON(cmd.OutOrStdout(), started)
					}
					_, err := fmt.Fprintf(cmd.OutOrStdout(), "Queued for task %d; it starts when the running turn completes.\n", task)
					return err
				}
				if detach {
					if asJSON {
						return writeJSON(cmd.OutOrStdout(), started)
					}
					_, err := fmt.Fprintf(cmd.OutOrStdout(), "Turn %d started on task %d. Follow it with `narby chat %d`.\n", started.TurnID, task, task)
					return err
				}
				after = started.After
			} else if detach {
				return usage(errors.New("--detach needs a message"))
			}
			r := &renderer{
				cmd: cmd, version: version, out: cmd.OutOrStdout(), json: asJSON, partial: partial,
				interactive: !asJSON && isTerminal(cmd.InOrStdin()) && isTerminal(cmd.OutOrStdout()),
				in:          bufio.NewReader(cmd.InOrStdin()), printed: map[string]string{}, chat: chat,
			}
			return r.follow(task, after)
		},
	}
	cmd.Flags().BoolVar(&detach, "detach", false, "Send the message and return without following")
	cmd.Flags().BoolVar(&queue, "queue", false, "If a turn is running, queue the message to start when it completes")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write one JSON event per line")
	cmd.Flags().BoolVar(&partial, "partial", false, "With --json, also write live reasoning and command output (reasoning.delta, output.delta)")
	cmd.Flags().Int64Var(&chat, "chat", 0, "Send to and show this chat `id` of the task (default: its current chat; see narby chat list)")
	prompt.addFlags(cmd)
	cmd.AddCommand(chatSubcommands(version)...)
	return cmd
}

// chatFlag is the --chat flag that addresses chat, or "" for the current one.
func chatFlag(chat int64) string {
	if chat == 0 {
		return ""
	}
	return fmt.Sprintf(" --chat %d", chat)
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
	partial     bool // --json also writes reasoning.delta and output.delta
	interactive bool
	in          *bufio.Reader
	printed     map[string]string // message text already shown from deltas, by item
	midLine     bool              // the last output did not end a line
	chat        int64             // the chat followed; the current one if 0
	outcome     string            // how the last turn shown ended
	failure     string
}

// followStream is streamSupervisor; tests replace it to simulate lags.
var followStream = streamSupervisor

func (r *renderer) follow(task, after int64) error {
	for attempt := 1; ; attempt++ {
		err := followStream(r.cmd, r.version, "session.follow", map[string]int64{"task": task, "after": after, "chat": r.chat}, func(raw json.RawMessage) error {
			var e store.Event
			if err := json.Unmarshal(raw, &e); err != nil {
				return err
			}
			if e.Seq > 0 {
				after = e.Seq
				attempt = 1 // give up only after lags in a row that made no progress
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

func (r *renderer) render(e store.Event) error {
	d, err := transcript.Decode(e)
	if err != nil {
		return err
	}
	if e.Type == "turn.completed" {
		r.outcome, r.failure = d.State, d.Error // sets the exit code, JSON or not
	}
	if r.json {
		// Like Claude Code's --include-partial-messages: live steps only on request.
		if !r.partial && (e.Type == "reasoning.delta" || e.Type == "output.delta") {
			return nil
		}
		return json.NewEncoder(r.out).Encode(e)
	}
	switch e.Type {
	case "delta":
		text := transcript.Clean(d.Text)
		r.printed[d.ItemID] += text
		if text != "" {
			fmt.Fprint(r.out, text)
			r.midLine = !strings.HasSuffix(text, "\n")
		}
		return nil
	case "message":
		text := transcript.Clean(d.Text)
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
		return nil
	}
	lines, err := transcript.Format(e)
	if err != nil {
		return err
	}
	for _, l := range lines {
		r.line("%s", l.Text)
	}
	if e.Type == "approval" {
		return r.approval(d)
	}
	return nil
}

// approval asks the user to answer an approval request that is still pending.
func (r *renderer) approval(d transcript.Data) error {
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
		r.line("  Answer with `narby approve %d` or `narby deny %d`.", d.ApprovalID, d.ApprovalID)
		return nil
	}
	for {
		fmt.Fprint(r.out, "  Allow? [y]es / [n]o / [c]ancel the turn: ")
		answer, err := r.in.ReadString('\n')
		if err != nil {
			r.line("")
			r.line("  Answer with `narby approve %d` or `narby deny %d`.", d.ApprovalID, d.ApprovalID)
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

// line prints one line; agent-provided text must already be cleaned.
func (r *renderer) line(format string, args ...any) {
	r.endLine()
	fmt.Fprintln(r.out, fmt.Sprintf(format, args...))
}

func newApproval() any { return &store.Approval{} }

// printApprovals shows each request whole, never cut: `narby approve` accepts
// what is shown.
func printApprovals(w io.Writer, approvals []store.Approval) error {
	if len(approvals) == 0 {
		_, err := fmt.Fprintln(w, "No approvals are waiting.")
		return err
	}
	for i, a := range approvals {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "Approval %d: task %d %s, %s, waiting %s\n", a.ID, a.TaskID, transcript.Clean(a.TaskTitle), a.Kind, time.Since(a.CreatedAt).Round(time.Second))
		detail := ansi.Hardwrap(transcript.Clean(a.Detail), 76, true) // cuts nothing: every space kept
		fmt.Fprintf(w, "  %s\n", strings.ReplaceAll(detail, "\n", "\n  "))
		if a.Cwd != "" {
			fmt.Fprintf(w, "  in %s\n", transcript.Clean(a.Cwd))
		}
		if a.Reason != "" {
			fmt.Fprintf(w, "  because: %s\n", transcript.Clean(a.Reason))
		}
	}
	return nil
}

func queueCommand(version string) *cobra.Command {
	var clear, send, asJSON bool
	cmd := &cobra.Command{
		Use:   "queue <task-id>",
		Short: "Show, clear or send messages queued for a task's next turn",
		Long: "Queued messages start one at a time after a turn completes. After a turn is\n" +
			"stopped or fails they wait until a message is sent or --send is used.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			task, err := parseID("task", args[0])
			if err != nil {
				return err
			}
			params := map[string]int64{"task": task}
			out := cmd.OutOrStdout()
			switch {
			case clear && send:
				return usage(errors.New("use --clear or --send, not both"))
			case clear:
				var r map[string]int64
				if err := callSupervisor(cmd, version, quickTimeout, "queue.clear", params, &r); err != nil {
					return err
				}
				_, err := fmt.Fprintf(out, "Cleared %d queued messages.\n", r["cleared"])
				return err
			case send:
				if err := callSupervisor(cmd, version, quickTimeout, "queue.send", params, nil); err != nil {
					return err
				}
				_, err := fmt.Fprintf(out, "Started the next queued message. Follow it with `narby chat %d`.\n", task)
				return err
			}
			var queue []store.Queued
			if err := callSupervisor(cmd, version, quickTimeout, "queue.list", params, &queue); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(out, queue)
			}
			if len(queue) == 0 {
				_, err := fmt.Fprintln(out, "Nothing is queued.")
				return err
			}
			for i, q := range queue {
				fmt.Fprintf(out, "%d. %s\n", i+1, transcript.Clean(q.Text))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "Drop every queued message")
	cmd.Flags().BoolVar(&send, "send", false, "Start the next queued message now")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}

// turnCommands steer or stop a running turn and answer its approval requests.
func turnCommands(version string) []*cobra.Command {
	var cancelTurn bool
	decide := func(decision func() string) func([]string) (any, error) {
		return func(args []string) (any, error) {
			id, err := parseID("approval", args[0])
			return map[string]any{"id": id, "decision": decision()}, err
		}
	}
	return []*cobra.Command{
		queueCommand(version),
		command{
			use: "steer <task-id> <message>", short: "Add a message to the task's running turn", args: cobra.ExactArgs(2),
			timeout: quickTimeout, method: "turn.steer", result: newMap,
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"task": id, "text": args[1]}, err
			},
			print: printLine("Added to the running turn.", func(any) []any { return nil }),
		}.build(version),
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
			print:  func(w io.Writer, r any) error { return printApprovals(w, *r.(*[]store.Approval)) },
		}.build(version),
		command{
			use: "approve <approval-id>", short: "Allow what the agent asked to do", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "approval.decide", result: newApproval,
			params: decide(func() string { return "accept" }),
			print: printLine("Approved %d: %s", func(r any) []any {
				a := r.(*store.Approval)
				return []any{a.ID, transcript.Clean(a.Detail)}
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
				return []any{a.ID, a.State, transcript.Clean(a.Detail)}
			}),
		}.build(version),
	}
}
