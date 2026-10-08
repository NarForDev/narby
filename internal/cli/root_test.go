package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/suki/internal/supervisor"
)

func execute(args ...string) (string, string, error) {
	var out, diagnostics bytes.Buffer
	command := NewCommand("test-version")
	command.SetIn(strings.NewReader(""))
	command.SetOut(&out)
	command.SetErr(&diagnostics)
	command.SetArgs(args)
	err := command.Execute()
	return out.String(), diagnostics.String(), err
}

func TestDoctorJSONDoesNotMixDiagnosticsIntoData(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	out, diagnostics, err := execute("doctor", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Authentication string `json:"authentication"`
		Checks         []struct {
			Name      string `json:"name"`
			Installed bool   `json:"installed"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid JSON: %v; output=%q", err, out)
	}
	if diagnostics != "" {
		t.Fatalf("unexpected diagnostics: %q", diagnostics)
	}
	if report.Authentication != "not_checked" {
		t.Fatalf("must not claim authentication: %+v", report)
	}
	for _, check := range report.Checks {
		if check.Name == "claude" && !check.Installed {
			return
		}
	}
	t.Fatal("missing Claude runtime was not reported")
}

func TestRoadmapSearchReturnsStructuredMatchingFeature(t *testing.T) {
	out, _, err := execute("roadmap", "--json", "--query", "OLLAMA")
	if err != nil {
		t.Fatal(err)
	}
	var features []struct {
		ID     int    `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &features); err != nil {
		t.Fatal(err)
	}
	if len(features) != 1 || features[0].ID != 3 || features[0].Status != "planned" {
		t.Fatalf("unexpected matching roadmap: %+v", features)
	}
}

func TestCommandsRejectUnexpectedArguments(t *testing.T) {
	for _, args := range [][]string{{"doctor", "extra"}, {"roadmap", "extra"}, {"version", "extra"}} {
		if _, _, err := execute(args...); err == nil {
			t.Errorf("accepted unexpected arguments: %v", args)
		}
	}
}

func TestNoninteractiveRootDisplaysHelp(t *testing.T) {
	out, _, err := execute()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "doctor") || !strings.Contains(out, "roadmap") {
		t.Fatalf("help missing commands: %q", out)
	}
}

func TestUIRejectsNoninteractiveInput(t *testing.T) {
	if _, _, err := execute("ui"); err == nil {
		t.Fatal("UI accepted noninteractive input")
	}
}

func TestStatusJSONReportsRunningSupervisor(t *testing.T) {
	dir := shortStateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- supervisor.Run(ctx, supervisor.Config{Dir: dir, Version: "test-version"}) }()
	t.Cleanup(func() { cancel(); <-done })

	// Wait until it serves, so `status` never launches a supervisor: in a test,
	// launching would re-execute the test binary.
	ready, err := supervisor.Connect(context.Background(), dir, "test-version", func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ready.Close()
	out, _, err := execute("status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		PID       int     `json:"pid"`
		Version   string  `json:"version"`
		LastCrash *string `json:"last_crash"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("invalid JSON: %v; output=%q", err, out)
	}
	if st.PID != os.Getpid() || st.Version != "test-version" || st.LastCrash != nil {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestSupervisorStopWithoutSupervisor(t *testing.T) {
	shortStateDir(t)
	out, _, err := execute("supervisor", "stop")
	if err != nil || !strings.Contains(out, "not running") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestSupervisorCommandsRejectUnexpectedArguments(t *testing.T) {
	shortStateDir(t)
	for _, args := range [][]string{{"status", "extra"}, {"supervisor", "run", "extra"}, {"supervisor", "stop", "extra"}} {
		if _, _, err := execute(args...); err == nil {
			t.Errorf("accepted unexpected arguments: %v", args)
		}
	}
}

// shortStateDir points SUKI_STATE_DIR at a short temporary path; Unix socket
// paths are limited to ~104 bytes.
func shortStateDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "suki")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("SUKI_STATE_DIR", dir)
	return dir
}

func TestRepoAndTaskCommandsEndToEnd(t *testing.T) {
	dir := shortStateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- supervisor.Run(ctx, supervisor.Config{Dir: dir, Version: "test-version"}) }()
	t.Cleanup(func() { cancel(); <-done })
	ready, err := supervisor.Connect(context.Background(), dir, "test-version", func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ready.Close()

	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "--allow-empty", "-m", "initial"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		out, _, err := execute(args...)
		if err != nil {
			t.Fatalf("suki %v: %v", args, err)
		}
		return out
	}
	if out := run("repo", "add", repo); !strings.Contains(out, "Registered repo 1") {
		t.Fatalf("repo add: %q", out)
	}
	run("task", "new", "1", "Fix login", "--objective", "Works offline", "--criterion", "tests pass")
	if out := run("task", "start", "1"); !strings.Contains(out, "suki/1-fix-login") {
		t.Fatalf("task start: %q", out)
	}
	var tasks []struct {
		State     string `json:"state"`
		Workspace struct {
			State string `json:"state"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal([]byte(run("task", "list", "--json")), &tasks); err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].State != "active" || tasks[0].Workspace.State != "ready" {
		t.Fatalf("task list: %+v", tasks)
	}
	if out := run("task", "show", "1"); !strings.Contains(out, "[ ] tests pass") || !strings.Contains(out, "Works offline") {
		t.Fatalf("task show: %q", out)
	}
	out := run("task", "goal", "1", "--objective", "Works on slow networks", "--criterion", "retries", "--criterion", "lint clean")
	if !strings.Contains(out, "Works on slow networks") || !strings.Contains(out, "[ ] lint clean") || strings.Contains(out, "tests pass") {
		t.Fatalf("task goal: %q", out)
	}
	if out := run("task", "note", "1", "reproduced the timeout"); !strings.Contains(out, "Noted on task 1") {
		t.Fatalf("task note: %q", out)
	}
	if out := run("task", "show", "1"); !strings.Contains(out, "reproduced the timeout") {
		t.Fatalf("note not shown: %q", out)
	}
	if out := run("repo", "list"); !strings.Contains(out, "ID") || !strings.Contains(out, filepath.Base(repo)) || strings.Contains(out, "missing") {
		t.Fatalf("repo list: %q", out)
	}
	if _, _, err := execute("repo", "remove", "1"); err == nil || !strings.Contains(err.Error(), "remove them first") {
		t.Fatalf("removed a repo with a live worktree: %v", err)
	}
	if out := run("workspace", "remove", "1"); !strings.Contains(out, "is kept") {
		t.Fatalf("workspace remove: %q", out)
	}
	run("task", "done", "1")
	if out := run("repo", "remove", "1"); !strings.Contains(out, "deleted 1 task(s)") {
		t.Fatalf("repo remove: %q", out)
	}
	var repos []any
	if err := json.Unmarshal([]byte(run("repo", "list", "--json")), &repos); err != nil || len(repos) != 0 {
		t.Fatalf("repo list after remove: %v %v", repos, err)
	}
}

func TestTaskCommandsValidateArguments(t *testing.T) {
	shortStateDir(t)
	for _, args := range [][]string{
		{"task", "start", "abc"}, {"task", "start", "0"}, {"task", "new", "1"},
		{"repo", "add"}, {"workspace", "remove", "1", "2"}, {"task", "list", "extra"},
	} {
		if _, _, err := execute(args...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
