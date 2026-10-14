package tui

import (
	"slices"
	"strings"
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
	{"model", "List the provider's models, or choose one: /model <id> [effort]"},
	{"effort", "Choose the next turns' reasoning effort: /effort <level>"},
	{"help", "How the TUI works"},
	{"quit", "Leave Suki; agents keep running"},
}

// curated lead the popup when nothing follows "/".
var curated = []string{"new", "plan", "review", "diff", "pr", "model", "effort", "fork", "chat", "sessions", "help", "quit"}

// slashEntry is a command the popup offers, without its "/".
type slashEntry struct{ line, desc string }

// slashEntries are the curated commands, then the TUI's own and every CLI
// command. A curated group with no command of its own lists its
// subcommands.
func slashEntries(cmds []Command) []slashEntry {
	all := append(slices.Clone(ownCommands), cmds...)
	var out []slashEntry
	seen := map[string]bool{}
	add := func(line, desc string) {
		if _, refused := unavailable[line]; !refused && !seen[line] {
			seen[line] = true
			out = append(out, slashEntry{line, desc})
		}
	}
	for _, name := range curated {
		desc := ""
		var subs []string
		for _, c := range all {
			if c.Path == name && desc == "" {
				desc = c.Short
			}
			if sub, ok := strings.CutPrefix(c.Path, name+" "); ok {
				subs = append(subs, sub)
			}
		}
		if desc == "" && len(subs) > 0 {
			desc = "subcommands: " + strings.Join(subs, ", ")
		}
		if desc != "" {
			add(name, desc)
		}
	}
	for _, c := range all {
		add(c.Path, c.Short)
	}
	return out
}

// slashMatches are the entries matching query, what follows "/", best
// first; ties keep their order, so the curated ones lead.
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
