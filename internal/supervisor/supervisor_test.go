package supervisor

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/NarForDev/suki/internal/store"
)

// stateDir is short because Unix socket paths are limited to ~104 bytes.
func stateDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "suki")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

type running struct {
	cancel context.CancelFunc
	done   chan error
}

func start(dir string, idle time.Duration) *running {
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- Run(ctx, Config{Dir: dir, Version: "test", IdleTimeout: idle}) }()
	return r
}

func (r *running) exit(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("supervisor did not exit")
		return nil
	}
}

func startServing(t *testing.T, dir string) *running {
	t.Helper()
	r := start(dir, 0)
	t.Cleanup(func() { r.cancel(); <-r.done })
	status(t, dir, func() error { return nil })
	return r
}

func status(t *testing.T, dir string, launch func() error) Status {
	t.Helper()
	client, err := Connect(context.Background(), dir, "test", launch)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var st Status
	if err := client.Call(context.Background(), "status", nil, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestConnectLaunchesSupervisorWhenNoneIsRunning(t *testing.T) {
	dir := stateDir(t)
	var r *running
	st := status(t, dir, func() error { r = start(dir, 0); return nil })
	t.Cleanup(func() { r.cancel(); <-r.done })
	if r == nil || st.PID != os.Getpid() || st.Version != "test" || st.LastCrash != nil {
		t.Fatalf("unexpected status: %+v", st)
	}
	launched := false
	status(t, dir, func() error { launched = true; return nil })
	if launched {
		t.Fatal("launched a second supervisor while one was running")
	}
}

func TestOnlyOneOfConcurrentSupervisorsServes(t *testing.T) {
	dir := stateDir(t)
	a, b := start(dir, 0), start(dir, 0)
	var loser, winner *running
	select {
	case err := <-a.done:
		loser, winner = a, b
		a.done <- err
	case err := <-b.done:
		loser, winner = b, a
		b.done <- err
	case <-time.After(10 * time.Second):
		t.Fatal("both supervisors kept running")
	}
	if err := loser.exit(t); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("losing supervisor: %v", err)
	}
	status(t, dir, func() error { return nil }) // the winner may still be starting
	winner.cancel()
	if err := winner.exit(t); err != nil {
		t.Fatal(err)
	}
}

func TestStatusReportsPreviousCrash(t *testing.T) {
	dir := stateDir(t)
	db, err := store.Open(dir + "/suki.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.StartRun(1, "old", time.Now()); err != nil { // never ended
		t.Fatal(err)
	}
	db.Close()
	startServing(t, dir)
	if st := status(t, dir, nil); st.LastCrash == nil {
		t.Fatal("unfinished previous run not reported as a crash")
	}
}

func TestStopShutsDownCleanly(t *testing.T) {
	dir := stateDir(t)
	r := start(dir, 0)
	status(t, dir, func() error { return nil })
	if pid, ok, err := lockOwner(dir); err != nil || !ok || pid != os.Getpid() {
		t.Fatalf("lock owner: pid=%d running=%v err=%v", pid, ok, err)
	}
	if err := Stop(context.Background(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := r.exit(t); err != nil {
		t.Fatal(err)
	}
	if err := Stop(context.Background(), dir, false); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("second stop: %v", err)
	}
	startServing(t, dir)
	if st := status(t, dir, nil); st.LastCrash != nil {
		t.Fatalf("clean stop recorded as crash at %v", st.LastCrash)
	}
}

func TestIdleSupervisorExits(t *testing.T) {
	dir := stateDir(t)
	r := start(dir, 200*time.Millisecond)
	status(t, dir, func() error { return nil })
	if err := r.exit(t); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := lockOwner(dir); ok {
		t.Fatal("lock still held after idle exit")
	}
}

func TestStopWithoutSupervisorReportsNotRunning(t *testing.T) {
	if err := Stop(context.Background(), stateDir(t), false); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("got %v", err)
	}
}
