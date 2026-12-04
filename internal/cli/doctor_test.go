package cli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/supervisor"
)

func TestDoctorReportsNoSupervisorWithoutStartingOne(t *testing.T) {
	dir := shortStateDir(t)
	out, _, err := execute("doctor", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.Supervisor != nil || report.SupervisorError != "not running" {
		t.Fatalf("report: %v %s", err, out)
	}
	if client, err := supervisor.Dial(context.Background(), dir); err == nil {
		client.Close()
		t.Fatal("doctor started a supervisor")
	}
	if text, _, err := execute("doctor"); err != nil || !strings.Contains(text, "Supervisor: not running\n") {
		t.Fatalf("text: %v\n%s", err, text)
	}
}

func TestDoctorReportsTheRunningSupervisor(t *testing.T) {
	serveWithCodex(t, codextest.Options{})
	out, _, err := execute("doctor", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.Supervisor == nil {
		t.Fatalf("report: %v %s", err, out)
	}
	d := report.Supervisor
	if d.Supervisor.PID != os.Getpid() || d.SchemaVersion != d.SchemaLatest || len(d.Processes) == 0 || d.Processes[0].PID != os.Getpid() {
		t.Fatalf("diagnostics: %+v", d)
	}
	text, _, err := execute("doctor")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Supervisor     pid ", "version test-version", "Database       schema ", "Running turns  0", "PID  ", "MEMORY"} {
		if !strings.Contains(text, want) {
			t.Fatalf("doctor output lacks %q:\n%s", want, text)
		}
	}
}
