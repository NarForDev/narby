package tui

import (
	"slices"
	"strings"

	"github.com/NarForDev/narby/internal/transcript"
)

// ownCommands are the "/" commands the TUI handles itself, described for
// the popup.
var ownCommands = []Command{
	{"new", `Create a task in this repository and start it: /new "title" [--provider name]`},
	{"sessions", "Tasks, repositories and what needs you (Ctrl+O)"},
	{"home", "The sessions overlay, as /sessions"},
	{"attention", "What needs you"},
	{"chat", "Open a task's tab: /chat <task>; list, new, select and fork manage its chats"},
	{"fork", "Fork this tab's chat, as /chat fork"},
	{"switch", "Continue this chat with another provider: /switch claude"},
	{"review", "Review this task's changes: files, diff, marks and comments; /review <sub> runs those commands"},
	{"model", "List the provider's models, or choose one: /model <id> [effort]"},
	{"effort", "Choose the next turns' reasoning effort: /effort <level>"},
	{"help", "How the TUI works"},
	{"quit", "Leave Narby; agents keep running"},
}

// slashGroups order the popup: each lists the top-level commands it holds,
// in the order shown. A command in none of them is shown under "More", so
// new commands appear without being listed here.
var slashGroups = []struct {
	name     string
	commands []string
}{
	{"Chat", []string{"new", "model", "effort", "switch", "plan", "delegate", "fork", "chat", "sessions", "home", "attention",
		"steer", "stop", "queue", "approvals", "approve", "deny", "snippet", "memory", "search", "export", "help", "quit"}},
	{"Review & ship", []string{"diff", "review", "comment", "check", "run", "commit", "push", "update",
		"pr", "ci", "todo", "stack"}},
	{"Setup", []string{"repo", "task", "preset", "personality", "models", "config", "scripts", "copy", "workspace",
		"usage", "codex", "claude", "github", "doctor", "status", "supervisor", "roadmap", "version"}},
}

// slashEntry is a command the popup offers, without its "/", and the group
// it is shown under.
type slashEntry struct{ line, desc, group string }

// groupOf is the group and position of a command's first word.
func groupOf(line string) (string, int) {
	word, _, _ := strings.Cut(line, " ")
	n := 0
	for _, g := range slashGroups {
		if i := slices.Index(g.commands, word); i >= 0 {
			return g.name, n + i
		}
		n += len(g.commands)
	}
	return "More", n
}

// slashEntries are every command, the TUI's own and the CLI's, by group.
// A command with subcommands but none of its own, such as "pr", is listed
// before them with their names.
func slashEntries(cmds []Command) []slashEntry {
	all := append(slices.Clone(ownCommands), cmds...)
	var out []slashEntry
	seen := map[string]bool{}
	add := func(line, desc string) {
		if _, refused := unavailable[line]; !refused && !seen[line] {
			seen[line] = true
			g, _ := groupOf(line)
			out = append(out, slashEntry{line, desc, g})
		}
	}
	for _, c := range all {
		word, _, sub := strings.Cut(c.Path, " ")
		if sub && !seen[word] && !slices.ContainsFunc(all, func(o Command) bool { return o.Path == word }) {
			var subs []string
			for _, o := range all {
				if s, ok := strings.CutPrefix(o.Path, word+" "); ok {
					subs = append(subs, s)
				}
			}
			add(word, "subcommands: "+strings.Join(subs, ", "))
		}
		add(c.Path, c.Short)
	}
	// By group, then by the command's place in it; a command's subcommands
	// keep their order after it.
	slices.SortStableFunc(out, func(x, y slashEntry) int {
		_, i := groupOf(x.line)
		_, j := groupOf(y.line)
		return i - j
	})
	return out
}

// slashMatches are the entries matching query, what follows "/". With no
// query they are all, by group; otherwise best first, ties in group order.
func (a *app) slashMatches(query string) []slashEntry {
	type scored struct {
		e     slashEntry
		score int
	}
	var ms []scored
	for _, e := range a.slash {
		if score, ok := fuzzy(query, e.line); ok {
			ms = append(ms, scored{e, score})
		}
	}
	slices.SortStableFunc(ms, func(x, y scored) int { return y.score - x.score })
	out := make([]slashEntry, len(ms))
	for i, m := range ms {
		out[i] = m.e
	}
	return out
}

// slashWindow is the popup's lines: entries around pick, each group's first
// shown under its name when headers is set, in at most rows lines.
func slashWindow(ms []slashEntry, pick, rows int, headers bool) []string {
	// cost is what showing ms[i] beside ms[j] adds: the entry, and its
	// group's name when the two differ.
	cost := func(i, j int) int {
		if headers && ms[i].group != ms[j].group {
			return 2
		}
		return 1
	}
	used := 1
	if headers {
		used = 2
	}
	lo, hi := pick, pick+1
	for grew := true; grew; {
		grew = false
		if hi < len(ms) && used+cost(hi, hi-1) <= rows {
			used, hi, grew = used+cost(hi, hi-1), hi+1, true
		}
		if lo > 0 && used+cost(lo-1, lo) <= rows {
			used, lo, grew = used+cost(lo-1, lo), lo-1, true
		}
	}
	var lines []string
	for i := lo; i < hi; i++ {
		desc := faint.Render(transcript.Clean(ms[i].desc))
		if headers && (i == lo || ms[i].group != ms[i-1].group) {
			lines = append(lines, faint.Render(ms[i].group))
		}
		line := "  /" + ms[i].line + "  " + desc
		if i == pick {
			line = bold.Render("▸ /"+ms[i].line) + "  " + desc
		}
		lines = append(lines, line)
	}
	return lines
}
