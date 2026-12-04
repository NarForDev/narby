package transcript

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

// toolOutputFields hold what commands printed and the diffs of proposed
// changes; an export without tool output drops them.
var toolOutputFields = []string{"output", "diff"}

// ForExport returns e with every string in its payload cleaned of terminal
// control and redacted, and without tool output unless toolOutput is set.
func ForExport(e store.Event, toolOutput bool) (store.Event, error) {
	var data any
	if err := json.Unmarshal(e.Data, &data); err != nil {
		return e, err
	}
	if m, ok := data.(map[string]any); ok && !toolOutput {
		for _, f := range toolOutputFields {
			delete(m, f)
		}
	}
	raw, err := json.Marshal(redactAll(data))
	e.Data = raw
	return e, err
}

func redactAll(v any) any {
	switch v := v.(type) {
	case string:
		return Redact(Clean(v))
	case map[string]any:
		for k, x := range v {
			v[k] = redactAll(x)
		}
	case []any:
		for i, x := range v {
			v[i] = redactAll(x)
		}
	}
	return v
}

// ExportHeader describes the conversation being exported.
type ExportHeader struct {
	TaskID   int64
	Title    string
	Project  string
	Provider string
	Exported time.Time
}

// Markdown writes events, already passed through ForExport, as a Markdown
// document.
func Markdown(w io.Writer, h ExportHeader, events []store.Event) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Task %d: %s\n\n", h.TaskID, Redact(Clean(h.Title)))
	provider := h.Provider
	if provider == "" {
		provider = "none yet"
	}
	fmt.Fprintf(&b, "Repo: %s · Provider: %s · Exported %s\n", Clean(h.Project), provider, h.Exported.Local().Format(time.DateTime))
	if len(events) == 0 {
		b.WriteString("\nNo conversation yet.\n")
	}
	for _, e := range events {
		d, err := Decode(e)
		if err != nil {
			return err
		}
		markdownEvent(&b, e, d)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func markdownEvent(b *strings.Builder, e store.Event, d Data) {
	para := func(format string, args ...any) { fmt.Fprintf(b, "\n"+format+"\n", args...) }
	switch e.Type {
	case "turn.started":
		para("## › %s\n\n%s", e.At.Local().Format(time.DateTime), d.Prompt)
	case "steer":
		para("**Added to the running turn:** %s", d.Text)
	case "message":
		para("%s", strings.TrimRight(d.Text, "\n"))
	case "plan":
		para("**Proposed plan:**\n\n%s", strings.TrimRight(d.Text, "\n"))
	case "reasoning":
		para("%s", quote(d.Text))
	case "command":
		status := d.Status
		if d.ExitCode != nil {
			status = fmt.Sprintf("exit %d", *d.ExitCode)
		}
		para("%s\n%s", Fence("sh", "$ "+d.Command), status)
		if d.Output != "" {
			para("%s", Fence("text", strings.TrimRight(d.Output, "\n")))
		}
	case "file_change":
		var lines []string
		for _, c := range d.Changes {
			mark := "changed"
			if d.Status != "completed" {
				mark = "not changed"
			}
			lines = append(lines, fmt.Sprintf("- %s `%s` (%s)", mark, c.Path, c.Kind))
		}
		para("%s", strings.Join(lines, "\n"))
	case "item":
		para("- %s %s", d.ItemType, d.Detail)
	case "notice":
		para("> **Notice:** %s", d.Text)
	case "error":
		para("> **Error:** %s", d.Message)
	case "approval":
		para("**Approval %d requested** (%s): %s", d.ApprovalID, d.Kind, d.Detail)
		if d.Reason != "" {
			para("Because: %s", d.Reason)
		}
		if d.Diff != "" {
			para("%s", Fence("diff", strings.TrimRight(d.Diff, "\n")))
		}
	case "approval.decided":
		para("Approval %d %s.", d.ApprovalID, d.State)
	case "usage":
		para("*Usage: %s*", UsageText(d))
	case "turn.completed":
		if d.Error != "" {
			para("*Turn %s: %s*", d.State, d.Error)
		} else {
			para("*Turn %s*", d.State)
		}
	}
}

func quote(s string) string {
	return "> " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n> ")
}

// Fence wraps s in a code block whose fence is longer than any run of
// backticks inside it.
func Fence(lang, s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", max(3, longest+1))
	return f + lang + "\n" + s + "\n" + f
}
