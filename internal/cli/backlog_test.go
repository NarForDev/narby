package cli

import (
	"strings"
	"testing"
)

func TestTaskEditAndBacklogListing(t *testing.T) {
	activeTask(t)
	for _, args := range [][]string{{"task", "new", "1", "Second"}, {"task", "new", "1", "Third"}} {
		if _, _, err := execute(args...); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := execute("task", "edit", "2", "--priority", "urgent", "--label", "bug", "--label", "UI",
		"--depends-on", "1", "--description", "Users time out.")
	for _, want := range []string{"Task 2: Second\n", "Priority:  urgent\n", "Labels:    bug, ui\n", "Needs:     tasks 1 (not done: 1)\n", "\nUsers time out.\n"} {
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("edit lacks %q: %v\n%s", want, err, out)
		}
	}
	if _, _, err := execute("task", "edit", "3", "--priority", "2", "--label", "bug"); err != nil {
		t.Fatal(err)
	}

	out, _, err = execute("task", "list", "--sort", "priority", "--label", "bug")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err != nil || len(lines) != 3 || !strings.HasPrefix(lines[1], "2 ") || !strings.HasPrefix(lines[2], "3 ") ||
		!strings.Contains(lines[1], "backlog, blocked") || !strings.Contains(lines[1], "urgent") || !strings.HasSuffix(lines[1], "Second [bug, ui]") ||
		!strings.Contains(lines[2], "medium") {
		t.Fatalf("list:\n%s", out)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"task", "edit", "2"}, "nothing to change"},
		{[]string{"task", "edit", "2", "--priority", "soon"}, "invalid priority"},
		{[]string{"task", "edit", "1", "--depends-on", "2"}, "already depends on"},
		{[]string{"task", "list", "--sort", "name"}, "sort must be"},
	} {
		if _, _, err := execute(c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
	out, _, err = execute("task", "edit", "2", "--unlabel", "ui", "--no-depends-on", "1", "--priority", "none", "--description", "", "--title", "Renamed")
	if err != nil || strings.Contains(out, "Labels:    bug, ui") || strings.Contains(out, "Needs:") || strings.Contains(out, "Priority:") ||
		!strings.Contains(out, "Task 2: Renamed\n") || !strings.Contains(out, "Labels:    bug\n") {
		t.Fatalf("removals:\n%s", out)
	}
}
