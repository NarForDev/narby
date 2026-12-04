package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/NarForDev/narby/internal/supervisor"
)

// The review screen lists the task's changed files and shows a patch;
// m marks a file reviewed, c comments on the selected line, and s sends
// the comments to the agent after asking.
func TestReviewScreen(t *testing.T) {
	dir, repo := serve(t), newRepo(t)
	c := client{version: "test", dir: dir}
	calls(t, c,
		[2]any{"project.add", map[string]string{"path": repo}},
		[2]any{"task.create", map[string]any{"project": 1, "title": "Fix"}},
		[2]any{"task.start", map[string]int64{"id": 1}},
	)
	var task supervisor.TaskView
	if err := c.call("task.show", map[string]int64{"id": 1}, &task); err != nil || task.Workspace == nil {
		t.Fatalf("task: %+v %v", task, err)
	}
	if err := os.WriteFile(filepath.Join(task.Workspace.Path, "greet.py"), []byte("print('hi')\nprint('bye')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := start(t, dir, repo)
	h.until("Fix · idle")
	h.key("ctrl+t")
	h.typeLine("/review")
	h.until("✗ open a task's tab to review its changes")
	h.key("ctrl+w")
	h.until("Fix · idle")

	h.typeLine("/review")
	h.until("1 file, +2 −0")
	h.until("▸ • greet.py  +2 −0")
	h.until("1 +print('hi')")

	h.key("m")
	h.until("Marked greet.py reviewed.")
	h.until("✓ greet.py")

	h.key("c") // not on a line yet
	h.until("Tab into the patch")
	h.key("tab")
	h.key("down")
	h.key("down") // the second added line
	h.key("c")
	h.until("Comment on greet.py:2")
	h.typeLine("say bye politely")
	h.until("Commented on greet.py:2")
	h.until("1 comment unsent")
	var comments []supervisor.CommentView
	if err := c.call("comment.list", map[string]any{"task": 1, "pending": true}, &comments); err != nil ||
		len(comments) != 1 || comments[0].Path != "greet.py" || comments[0].Start != 2 || !comments[0].Worktree || comments[0].Body != "say bye politely" {
		t.Fatalf("comments: %+v %v", comments, err)
	}

	h.key("s")
	h.until("Send 1 comment to the agent?")
	h.key("n") // anything but y keeps them
	h.untilGone("Send 1 comment")
	h.key("s")
	h.key("y")
	h.until("Sent 1 comment to the agent.")
	h.untilGone("comment unsent")

	// Narrow terminals stack the list above the patch, within the width.
	h.update(tea.WindowSizeMsg{Width: 70, Height: 24})
	h.until("╰─")
	for _, l := range strings.Split(h.view(), "\n") {
		if w := lipgloss.Width(l); w > 70 {
			t.Fatalf("line %d wide: %q", w, l)
		}
	}
	h.until("print('bye')")
	h.update(tea.WindowSizeMsg{Width: 100, Height: 40})

	h.key("w")
	h.until("changes uncommitted")
	h.until("greet.py") // untracked, so uncommitted too
	h.key("w")
	h.until("changes since the task started")

	h.key("esc")
	h.untilGone("Sent 1 comment")
	h.until("Fix · ")

	h.typeLine("/review status")
	h.until("│ ran: review status 1")
}
