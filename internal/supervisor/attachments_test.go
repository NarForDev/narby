package supervisor

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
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
		"traversal":    {attachParams{Path: "src/../../x"}, "bad_request"},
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
		".git file":    {attachParams{Path: ".git"}, "bad_request"},
		".git alias":   {attachParams{Path: ".GIT."}, "bad_request"},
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
	if err := call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: ".git"}, nil); err == nil || !strings.Contains(err.Error(), "in .git") {
		t.Errorf(".git: %v", err)
	}
	// On Windows a colon is no file name: a range written wrong says so.
	if err := call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: "src/a.go:abc"}, nil); runtime.GOOS == "windows" && (err == nil || !strings.Contains(err.Error(), "a line range is")) {
		t.Errorf("bad range: %v", err)
	}
	// The big file can be attached a line range at a time.
	must(t, call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: "big.txt", Start: 1, End: 1}, nil))
}

// junction makes link a Windows directory junction to target, which
// filepath.EvalSymlinks does not follow; it skips elsewhere.
func junction(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("junctions are a Windows feature")
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
}

// TestAttachmentRefusesJunctionsOut: a junction in the worktree, which an
// agent's command can create, must not let an attachment read outside it.
func TestAttachmentRefusesJunctionsOut(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret\n"), 0o600))
	junction(t, filepath.Join(task.Workspace.Path, "junc"), outside)
	if err := call(t, dir, "attachment.read", attachParams{Task: task.ID, Path: "junc/secret.txt"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("read through a junction: %v", err)
	}
}
