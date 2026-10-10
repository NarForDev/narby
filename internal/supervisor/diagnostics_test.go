package supervisor

import (
	"context"
	"os"
	"testing"
)

func TestDiagnosticsOverIPC(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var d Diagnostics
	must(t, call(t, dir, "diagnostics", nil, &d))
	if d.Supervisor.PID != os.Getpid() || d.Supervisor.Version != "test" {
		t.Fatalf("supervisor: %+v", d.Supervisor)
	}
	if d.SchemaVersion == 0 || d.SchemaVersion != d.SchemaLatest {
		t.Fatalf("schema %d of %d", d.SchemaVersion, d.SchemaLatest)
	}
	if d.RunningTurns == nil || len(d.RunningTurns) != 0 {
		t.Fatalf("running turns: %#v", d.RunningTurns)
	}
	if d.ProcessError != "" || len(d.Processes) == 0 || d.Processes[0].PID != os.Getpid() || d.Processes[0].Memory == 0 {
		t.Fatalf("processes: %+v (%s)", d.Processes, d.ProcessError)
	}
}

func TestDialDoesNotLaunch(t *testing.T) {
	if client, err := Dial(context.Background(), stateDir(t)); err == nil {
		client.Close()
		t.Fatal("dialed a supervisor that is not running")
	}
}
