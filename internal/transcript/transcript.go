// Package transcript turns a session's stored events into the lines shown to
// the user, the same way in `narby chat` and the TUI. All agent-provided text
// is cleaned of terminal control.
package transcript

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

// Kind says what a line means, so a client can color it.
type Kind int

const (
	Plain     Kind = iota
	Prompt         // the user's message
	Good           // success
	Bad            // failure
	Warn           // needs attention: notices, errors, approval requests
	Reply          // the agent's reply, which a client may color by provider
	Reasoning      // the agent's reasoning, which a client may collapse
)

// Line is one line of output, already cleaned.
type Line struct {
	Kind     Kind
	Text     string
	Provider string // a Reply's agent, when a client knows it
}

// Data is the payload of every event type; each sets only its own fields.
type Data struct {
	Prompt     string `json:"prompt"`
	Plan       bool   `json:"plan"`     // turn.started: a read-only plan-mode turn
	Provider   string `json:"provider"` // turn.started: the agent that runs it
	Text       string `json:"text"`
	Cleared    int64  `json:"cleared"` // queue.cleared: how many queued messages were dropped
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
	// usage
	InputTokens       int64    `json:"input_tokens"`
	CachedInputTokens int64    `json:"cached_input_tokens"`
	OutputTokens      int64    `json:"output_tokens"`
	SessionCostUSD    *float64 `json:"session_cost_usd"`
}

// UsageText summarizes a usage event in one short line.
func UsageText(d Data) string {
	s := fmt.Sprintf("%d tokens in", d.InputTokens)
	if d.CachedInputTokens > 0 {
		s += fmt.Sprintf(" (%d cached)", d.CachedInputTokens)
	}
	s += fmt.Sprintf(", %d out", d.OutputTokens)
	if d.SessionCostUSD != nil {
		s += fmt.Sprintf(" · conversation ≈ $%.4f (Claude Code's estimate)", *d.SessionCostUSD)
	}
	return s
}

// Decode reads an event's payload.
func Decode(e store.Event) (Data, error) {
	var d Data
	err := json.Unmarshal(e.Data, &d)
	return d, err
}

// Format returns the lines for an event. A message is its whole text; a
// delta, which only streams part of one, has no lines.
func Format(e store.Event) ([]Line, error) {
	d, err := Decode(e)
	if err != nil {
		return nil, err
	}
	var out []Line
	add := func(kind Kind, format string, args ...any) {
		out = append(out, Line{Kind: kind, Text: Clean(fmt.Sprintf(format, args...))})
	}
	switch e.Type {
	case "turn.started":
		add(Prompt, "› %s", d.Prompt)
		if d.Plan {
			add(Warn, "  plan mode: read-only, the agent proposes a plan")
		}
	case "steer":
		add(Prompt, "› %s (added to the running turn)", d.Text)
	case "queued":
		add(Plain, "⧗ queued: %s", d.Text)
	case "queue.cleared":
		add(Plain, "⧗ queue cleared: %d queued message(s) dropped", d.Cleared)
	case "message":
		for _, l := range strings.Split(strings.TrimRight(d.Text, "\n"), "\n") {
			add(Reply, "%s", l)
		}
	case "plan":
		add(Warn, "▸ proposed plan:")
		for _, l := range strings.Split(strings.TrimRight(d.Text, "\n"), "\n") {
			add(Plain, "  %s", l)
		}
	case "reasoning":
		add(Reasoning, "· %s", d.Text)
	case "command.started":
		add(Plain, "$ %s", d.Command)
	case "command":
		switch {
		case d.Status == "declined":
			add(Plain, "  declined")
			return out, nil
		case d.ExitCode != nil:
			took := ""
			if d.DurationMs != nil {
				took = fmt.Sprintf(" in %s", (time.Duration(*d.DurationMs) * time.Millisecond).Round(time.Millisecond))
			}
			kind := Plain
			if *d.ExitCode != 0 {
				kind = Bad
			}
			add(kind, "  exit %d%s", *d.ExitCode, took)
		default:
			add(Plain, "  %s", d.Status)
		}
		lines := strings.Split(strings.TrimRight(d.Output, "\n"), "\n")
		if len(lines) > 10 {
			lines = append([]string{"…"}, lines[len(lines)-10:]...)
		}
		for _, l := range lines {
			if l != "" {
				add(Plain, "  │ %s", l)
			}
		}
	case "file_change":
		for _, c := range d.Changes {
			if d.Status == "completed" {
				add(Plain, "  ✎ %s (%s)", c.Path, c.Kind)
			} else {
				add(Bad, "  ✗ not changed: %s (%s)", c.Path, c.Kind)
			}
		}
	case "item":
		add(Plain, "  %s %s", d.ItemType, d.Detail)
	case "notice":
		add(Warn, "! %s", d.Text)
	case "error":
		add(Bad, "! %s", d.Message)
	case "approval":
		if d.Kind == "command" {
			add(Warn, "? The agent asks to run: %s", d.Detail)
			add(Plain, "  in %s", d.Cwd)
		} else {
			add(Warn, "? The agent asks to change: %s", d.Detail)
		}
		if d.Reason != "" {
			add(Plain, "  because: %s", d.Reason)
		}
		if d.Diff != "" {
			lines := strings.Split(strings.TrimRight(d.Diff, "\n"), "\n")
			if len(lines) > 40 {
				lines = append(lines[:40], fmt.Sprintf("… %d more lines", len(lines)-40))
			}
			for _, l := range lines {
				add(Plain, "  │ %s", l)
			}
		}
	case "approval.decided":
		add(Plain, "  approval %d %s", d.ApprovalID, d.State)
	case "usage":
		add(Plain, "  %s", UsageText(d))
	case "turn.completed":
		switch d.State {
		case "completed":
			add(Good, "✓ turn completed")
		case "interrupted":
			add(Warn, "■ turn interrupted")
		default:
			add(Bad, "✗ turn %s: %s", d.State, d.Error)
		}
	}
	return out, nil
}

var escapeSequence = regexp.MustCompile(`\x1b(\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|.)`)

// Clean removes terminal escape sequences and control characters (except
// newline and tab) from text the agent produced, so it cannot move the
// cursor, change colours or rename the window. Bidirectional formatting
// characters, which can make text display in a different order than it
// reads (CVE-2021-42574), are shown as <U+XXXX>.
func Clean(s string) string {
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
