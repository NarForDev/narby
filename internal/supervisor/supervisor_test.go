package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

// stateDir is short because Unix socket paths are limited to ~104 bytes. It
// is made private at once, since some tests fill it before Run would.
func stateDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "narby")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := ensureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

type running struct {
	cancel context.CancelFunc
	done   chan error
}

func start(dir string, idle time.Duration) *running {
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{cancel: cancel, done: make(chan error, 1)}
	go func() {
		r.done <- Run(ctx, Config{Dir: dir, Version: "test", IdleTimeout: idle, Ollama: "http://127.0.0.1:1"})
	}()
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

// holdLock acts as a supervisor that is alive but has not started listening,
// as one migrating a large database is. startGrace is shortened meanwhile.
func holdLock(t *testing.T, dir string) {
	t.Helper()
	grace := startGrace
	startGrace = 100 * time.Millisecond
	t.Cleanup(func() { startGrace = grace })
	lock, err := lockInstance(lockPath(dir))
	must(t, err)
	t.Cleanup(lock.release)
	must(t, lock.writePID(os.Getpid()))
}

func TestConnectWaitsForASupervisorThatIsSlowToListen(t *testing.T) {
	dir := stateDir(t)
	holdLock(t, dir)
	server := ipc.NewServer("test", func(string, json.RawMessage) (any, error) { return struct{}{}, nil })
	t.Cleanup(func() { server.Close(time.Second) })
	delay := 10 * startGrace // long past the grace period
	go func() {
		time.Sleep(delay)
		if listener, err := net.Listen("unix", socketPath(dir)); err == nil {
			server.Serve(listener)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := Connect(ctx, dir, "test", func() error { return nil })
	if err != nil {
		t.Fatalf("gave up on a starting supervisor: %v", err)
	}
	client.Close()
}

func TestConnectStopsWaitingAtTheCallersDeadline(t *testing.T) {
	dir := stateDir(t)
	holdLock(t, dir) // never listens
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	began := time.Now()
	_, err := Connect(ctx, dir, "test", func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "did not respond in time") || time.Since(began) > 10*time.Second {
		t.Fatalf("after %v: %v", time.Since(began), err)
	}
}

func TestConnectReportsASupervisorThatNeverStarted(t *testing.T) {
	grace := startGrace
	startGrace = 100 * time.Millisecond
	defer func() { startGrace = grace }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	began := time.Now()
	_, err := Connect(ctx, stateDir(t), "test", func() error { return nil }) // launches nothing
	if err == nil || !strings.Contains(err.Error(), "not running") || time.Since(began) > 10*time.Second {
		t.Fatalf("after %v: %v", time.Since(began), err)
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
	db, err := store.Open(dir + "/narby.db")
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

// TestLongStateDirIsExplained: a socket path longer than the OS allows
// fails with "invalid argument" unless Narby says what is wrong first.
func TestLongStateDirIsExplained(t *testing.T) {
	dir := filepath.Join(stateDir(t), strings.Repeat("d", 120))
	explained := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "bytes, longer than") && strings.Contains(err.Error(), "NARBY_STATE_DIR")
	}
	_, err := Connect(context.Background(), dir, "test", func() error {
		t.Error("launched a supervisor that cannot listen")
		return nil
	})
	if !explained(err) {
		t.Fatalf("connect: %v", err)
	}
	if _, err := Dial(context.Background(), dir); !explained(err) {
		t.Fatalf("dial: %v", err)
	}
	if err := Run(context.Background(), Config{Dir: dir, Version: "test"}); !explained(err) {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created the state dir anyway: %v", err)
	}
	if err := checkSocketPath(stateDir(t)); err != nil {
		t.Fatalf("short dir: %v", err)
	}
}

func TestStopWithoutSupervisorReportsNotRunning(t *testing.T) {
	if err := Stop(context.Background(), stateDir(t), false); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("got %v", err)
	}
}
