package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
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
