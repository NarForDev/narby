package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/suki/internal/codex/codextest"
)

func TestReadAttachmentStaysInTheWorktree(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	if err := call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: "a.txt"}, nil); errCode(err) != "conflict" {
		t.Fatalf("before the worktree exists: %v", err)
	}
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	wt := task.Workspace.Path
	outside := filepath.Join(t.TempDir(), "secret.txt")
	for name, data := range map[string]string{
		filepath.Join(wt, "src", "a.go"): "one\ntwo\nthree\nfour\n",
		filepath.Join(wt, "empty.txt"):   "",
		filepath.Join(wt, "bin.dat"):     "text\x00more",
		filepath.Join(wt, "latin1.txt"):  "caf\xe9",
		filepath.Join(wt, "big.txt"):     strings.Repeat("x\n", maxPrompt/2+1),
		outside:                          "secret",
	} {
		must(t, os.MkdirAll(filepath.Dir(name), 0o755))
		must(t, os.WriteFile(name, []byte(data), 0o600))
	}

	var a Attachment
	must(t, call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: "src/a.go"}, &a))
	if a.Path != "src/a.go" || a.Start != 1 || a.End != 4 || a.Lines != 4 || a.Text != "one\ntwo\nthree\nfour\n" {
		t.Fatalf("whole file: %+v", a)
	}
	must(t, call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: filepath.Join(wt, "src", "a.go"), Start: 2, End: 3}, &a))
	if a.Start != 2 || a.End != 3 || a.Text != "two\nthree\n" {
		t.Fatalf("absolute path, lines 2-3: %+v", a)
	}
	must(t, call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: "src/a.go", Start: 4, End: 99}, &a))
	if a.End != 4 || a.Text != "four\n" {
		t.Fatalf("range past the end: %+v", a)
	}
	must(t, call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: "empty.txt"}, &a))
	if a.Text != "" || a.Lines != 0 {
		t.Fatalf("empty file: %+v", a)
	}

	link := filepath.Join(wt, "link.txt")
	symlinks := os.Symlink(outside, link) == nil
	for name, c := range map[string]struct {
		p    attachParams
		code string
	}{
		"parent":       {attachParams{Path: "../" + filepath.Base(wt)}, "bad_request"},
		"traversal":    {attachParams{Path: "src/../../x"}, "not_found"},
		"absolute":     {attachParams{Path: outside}, "bad_request"},
		"directory":    {attachParams{Path: "src"}, "bad_request"},
		"binary":       {attachParams{Path: "bin.dat"}, "bad_request"},
		"not utf-8":    {attachParams{Path: "latin1.txt"}, "bad_request"},
		"too big":      {attachParams{Path: "big.txt"}, "bad_request"},
		"missing":      {attachParams{Path: "nope.txt"}, "not_found"},
		"after end":    {attachParams{Path: "src/a.go", Start: 5, End: 6}, "bad_request"},
		"reversed":     {attachParams{Path: "src/a.go", Start: 3, End: 2}, "bad_request"},
		"unknown task": {attachParams{Task: 999, Path: "src/a.go"}, "not_found"},
		"link outside": {attachParams{Path: "link.txt"}, "bad_request"},
	} {
		if name == "link outside" && !symlinks {
			continue // creating symbolic links needs a privilege on Windows
		}
		if c.p.Task == 0 {
			c.p.Task = task.ID
		}
		if err := call(t, dir, "attachment.read", c.p, nil); errCode(err) != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
	// The big file can be attached a line range at a time.
	must(t, call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: "big.txt", Start: 1, End: 1}, nil))
}
