package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/NarForDev/narby/internal/git"
)

func TestReviewMarksFollowFileContent(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	must(t, os.WriteFile(filepath.Join(repo, "old.txt"), []byte("old\n"), 0o600))
	for _, args := range [][]string{{"add", "old.txt"}, {"commit", "-q", "-m", "old"}} {
		if _, err := git.Run(context.Background(), repo, git.DefaultTimeout, args...); err != nil {
			t.Fatal(err)
		}
	}
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	if err := call(t, dir, "review.mark", reviewMarkParams{Task: task.ID, Paths: []string{"a.go"}}, nil); errCode(err) != "conflict" {
		t.Fatalf("mark before start: %v", err)
	}
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	wt := task.Workspace.Path
	edit := func(name, content string) {
		t.Helper()
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(wt, name)), 0o700))
		must(t, os.WriteFile(filepath.Join(wt, name), []byte(content), 0o600))
	}
	edit("a.go", "package a\n")
	edit("sub/b.go", "package b\n")
	must(t, os.Remove(filepath.Join(wt, "old.txt")))
	states := func(method string, params any) map[string]string {
		t.Helper()
		var status ReviewStatus
		must(t, call(t, dir, method, params, &status))
		got := map[string]string{}
		for _, f := range status.Files {
			got[f.Path] = f.State
			if (f.ReviewedAt == nil) != (f.State == "unreviewed") {
				t.Errorf("%s: %s, reviewed at %v", f.Path, f.State, f.ReviewedAt)
			}
		}
		return got
	}
	expect := func(got map[string]string, want map[string]string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("states %v, want %v", got, want)
		}
		for path, state := range want {
			if got[path] != state {
				t.Fatalf("states %v, want %v", got, want)
			}
		}
	}
	status := taskParams{Task: task.ID}

	expect(states("review.status", status), map[string]string{"a.go": "unreviewed", "sub/b.go": "unreviewed", "old.txt": "unreviewed"})
	expect(states("review.mark", reviewMarkParams{Task: task.ID, Paths: []string{"a.go", `sub\b.go`, "./old.txt"}}),
		map[string]string{"a.go": "reviewed", "sub/b.go": "reviewed", "old.txt": "reviewed"})

	edit("a.go", "package a // edited\n")
	edit("old.txt", "back\n")
	expect(states("review.status", status), map[string]string{"a.go": "changed", "sub/b.go": "reviewed", "old.txt": "changed"})

	// Committing the reviewed content keeps it reviewed; restoring it does too.
	edit("a.go", "package a\n")
	must(t, os.Remove(filepath.Join(wt, "old.txt")))
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "-m", "work"}} {
		if _, err := git.Run(context.Background(), wt, git.DefaultTimeout, args...); err != nil {
			t.Fatal(err)
		}
	}
	expect(states("review.status", status), map[string]string{"a.go": "reviewed", "sub/b.go": "reviewed", "old.txt": "reviewed"})

	for _, tc := range []struct {
		paths []string
		code  string
	}{
		{nil, "bad_request"},
		{[]string{"a.go", "unchanged.go"}, "not_found"},
		{[]string{"../outside"}, "not_found"},
	} {
		if err := call(t, dir, "review.mark", reviewMarkParams{Task: task.ID, Paths: tc.paths}, nil); errCode(err) != tc.code {
			t.Errorf("mark %v: %v, want %s", tc.paths, err, tc.code)
		}
	}
	if err := call(t, dir, "review.status", taskParams{Task: 99}, nil); errCode(err) != "not_found" {
		t.Fatalf("status of an unknown task: %v", err)
	}
}
