package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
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
	ready, err := supervisor.Connect(context.Background(), dir, func() error { return nil })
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
