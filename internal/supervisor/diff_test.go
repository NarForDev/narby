package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/git"
)

func TestTaskDiffSelectsCommitsRangesAndTheWorktree(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	wt := task.Workspace.Path
	commit := func(name, content string) string {
		t.Helper()
		must(t, os.WriteFile(filepath.Join(wt, name), []byte(content), 0o600))
		for _, args := range [][]string{{"add", name}, {"commit", "-q", "-m", name}} {
			if _, err := git.Run(context.Background(), wt, git.DefaultTimeout, args...); err != nil {
				t.Fatal(err)
			}
		}
		head, err := git.ResolveCommit(context.Background(), wt, "HEAD")
		must(t, err)
		return head
	}
	first := commit("a.txt", "a\n")
	second := commit("b.txt", "b\n")
	must(t, os.WriteFile(filepath.Join(wt, "c.txt"), []byte("c\n"), 0o600))
	paths := func(d TaskDiff) string {
		var names []string
		for _, f := range d.Files {
			names = append(names, f.Path)
		}
		return strings.Join(names, " ")
	}

	for _, tc := range []struct {
		params   diffParams
		from, to string
		files    string
	}{
		{diffParams{}, task.Workspace.BaseCommit, "", "a.txt b.txt c.txt"},
		{diffParams{Commit: "HEAD"}, first, second, "b.txt"},
		{diffParams{Commit: first[:10]}, task.Workspace.BaseCommit, first, "a.txt"},
		{diffParams{Range: first + "..HEAD"}, first, second, "b.txt"},
		{diffParams{Range: "main..HEAD", Stat: true}, task.Workspace.BaseCommit, second, "a.txt b.txt"},
		{diffParams{Worktree: true}, second, "", "c.txt"},
	} {
		tc.params.ID = task.ID
		var d TaskDiff
		must(t, call(t, dir, "task.diff", tc.params, &d))
		if d.From != tc.from || d.To != tc.to || paths(d) != tc.files || d.Base != task.Workspace.BaseCommit || (d.Patch == "") != tc.params.Stat {
			t.Errorf("%+v: from %s to %s, files %q, patch %q", tc.params, d.From, d.To, paths(d), d.Patch)
		}
	}

	for _, tc := range []struct {
		params diffParams
		code   string
	}{
		{diffParams{Commit: "HEAD", Worktree: true}, "bad_request"},
		{diffParams{Commit: "HEAD", Range: "main..HEAD"}, "bad_request"},
		{diffParams{Range: "main"}, "bad_request"},
		{diffParams{Range: "main...HEAD"}, "bad_request"},
		{diffParams{Range: "..HEAD"}, "bad_request"},
		{diffParams{Commit: "no-such-branch"}, "not_found"},
		{diffParams{Commit: "--output=x"}, "not_found"},
		{diffParams{Range: "main..no-such-branch"}, "not_found"},
	} {
		tc.params.ID = task.ID
		if err := call(t, dir, "task.diff", tc.params, nil); errCode(err) != tc.code {
			t.Errorf("%+v: %v, want %s", tc.params, err, tc.code)
		}
	}
}
