package supervisor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

// runChecks streams check.run and returns the results.
func runChecks(t *testing.T, dir string, p checkRunParams) ([]store.CheckRun, error) {
	t.Helper()
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	var runs []store.CheckRun
	err = client.Stream(context.Background(), "check.run", p, func(raw json.RawMessage) error {
		var r store.CheckRun
		must(t, json.Unmarshal(raw, &r))
		runs = append(runs, r)
		return nil
	})
	return runs, err
}

func TestChecksOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	if _, err := runChecks(t, dir, checkRunParams{Task: task.ID}); errCode(err) != "conflict" {
		t.Fatalf("run before start: %v", err)
	}
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if _, err := runChecks(t, dir, checkRunParams{Task: task.ID}); errCode(err) != "conflict" || !strings.Contains(err.Error(), "no checks") {
		t.Fatalf("run with no checks: %v", err)
	}

	for name, p := range map[string]checkAddParams{
		"bad name":     {Repo: project.ID, Name: "-x", Argv: []string{"git"}},
		"no command":   {Repo: project.ID, Name: "x"},
		"long timeout": {Repo: project.ID, Name: "x", Argv: []string{"git"}, TimeoutMS: 3 * 3600 * 1000},
		"NUL argument": {Repo: project.ID, Name: "x", Argv: []string{"git", "a\x00b"}},
	} {
		if err := call(t, dir, "check.add", p, nil); errCode(err) != "bad_request" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := call(t, dir, "check.add", checkAddParams{Repo: 99, Name: "x", Argv: []string{"git"}}, nil); errCode(err) != "not_found" {
		t.Fatalf("unknown repo: %v", err)
	}
	var gitStatus, lint store.Check
	must(t, call(t, dir, "check.add", checkAddParams{Repo: project.ID, Name: "status", Argv: []string{"git", "status", "--short"}}, &gitStatus))
	must(t, call(t, dir, "check.add", checkAddParams{Repo: project.ID, Name: "lint", Argv: []string{"git", "no-such-command"}, TimeoutMS: 60000}, &lint))
	if gitStatus.TimeoutMS != 600000 || lint.TimeoutMS != 60000 {
		t.Fatalf("timeouts: %d %d", gitStatus.TimeoutMS, lint.TimeoutMS)
	}
	if err := call(t, dir, "check.add", checkAddParams{Repo: project.ID, Name: "lint", Argv: []string{"git"}}, nil); errCode(err) != "conflict" {
		t.Fatalf("duplicate: %v", err)
	}
	var list []store.Check
	must(t, call(t, dir, "check.list", repoParams{Repo: project.ID}, &list))
	if len(list) != 2 || list[0].Name != "lint" || list[1].Name != "status" {
		t.Fatalf("list: %+v", list)
	}

	if _, err := runChecks(t, dir, checkRunParams{Task: task.ID, Names: []string{"nope"}}); errCode(err) != "not_found" {
		t.Fatalf("unknown check: %v", err)
	}
	runs, err := runChecks(t, dir, checkRunParams{Task: task.ID})
	must(t, err)
	if len(runs) != 2 || runs[0].State != "failed" || *runs[0].ExitCode == 0 || !strings.Contains(runs[0].Output, "no-such-command") ||
		runs[1].State != "passed" || runs[1].ID == 0 || runs[1].Fingerprint == "" {
		t.Fatalf("runs: %+v", runs)
	}
	if st := status(t, dir, func() error { return nil }); st.Operations != 0 {
		t.Fatalf("operations after the run: %d", st.Operations)
	}

	var results []CheckStatus
	must(t, call(t, dir, "check.results", taskParams{Task: task.ID}, &results))
	if len(results) != 2 || results[0].Run == nil || results[0].Run.State != "failed" || results[0].Stale || results[1].Stale {
		t.Fatalf("results: %+v", results)
	}
	must(t, os.WriteFile(filepath.Join(task.Workspace.Path, "new.go"), []byte("package x\n"), 0o600))
	must(t, call(t, dir, "check.results", taskParams{Task: task.ID}, &results))
	if !results[0].Stale || !results[1].Stale {
		t.Fatalf("results after a change: %+v", results)
	}
	if _, err := runChecks(t, dir, checkRunParams{Task: task.ID, Names: []string{"status"}}); err != nil {
		t.Fatal(err)
	}
	must(t, call(t, dir, "check.results", taskParams{Task: task.ID}, &results))
	if !results[0].Stale || results[1].Stale {
		t.Fatalf("results after rerunning status: %+v", results)
	}

	// Checks and agent turns take turns with the worktree.
	must(t, call(t, dir, "turn.start", turnStartParams{Task: task.ID, Text: "wait for me"}, nil))
	if _, err := runChecks(t, dir, checkRunParams{Task: task.ID}); errCode(err) != "conflict" {
		t.Fatalf("run during a turn: %v", err)
	}
	must(t, call(t, dir, "turn.stop", taskParams{Task: task.ID}, nil))

	var removed store.Check
	must(t, call(t, dir, "check.remove", idParams{ID: lint.ID}, &removed))
	if err := call(t, dir, "check.remove", idParams{ID: lint.ID}, nil); errCode(err) != "not_found" {
		t.Fatalf("removed twice: %v", err)
	}
	must(t, call(t, dir, "check.results", taskParams{Task: task.ID}, &results))
	if len(results) != 1 || results[0].Name != "status" {
		t.Fatalf("results after remove: %+v", results)
	}
}
