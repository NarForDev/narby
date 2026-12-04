package scripts

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const marker = "narby-fake-script"

// TestMain makes the test binary a script when started with marker:
// `<binary> narby-fake-script <action>`.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == marker {
		os.Exit(fake(os.Args[2]))
	}
	os.Exit(m.Run())
}

func fake(action string) int {
	switch action {
	case "env":
		wd, _ := os.Getwd()
		fmt.Printf("%s %s\n", filepath.Base(wd), os.Getenv("NARBY_TEST_VALUE"))
		return 0
	case "fail":
		fmt.Fprintln(os.Stderr, "setup broke")
		return 4
	case "hang":
		time.Sleep(time.Minute)
	}
	return 2
}

func script(action string) []string { return []string{os.Args[0], marker, action} }

func TestRunUsesDirAndEnv(t *testing.T) {
	dir := t.TempDir()
	r := Run(context.Background(), Command{
		Argv: script("env"), Dir: dir, Env: append(os.Environ(), "NARBY_TEST_VALUE=from-config"), Timeout: time.Minute,
	})
	if r.State != "passed" || *r.ExitCode != 0 || r.Output != filepath.Base(dir)+" from-config\n" {
		t.Fatalf("%+v", r)
	}
}

func TestRunReportsFailureTimeoutAndMissingProgram(t *testing.T) {
	dir := t.TempDir()
	r := Run(context.Background(), Command{Argv: script("fail"), Dir: dir, Timeout: time.Minute})
	if r.State != "failed" || *r.ExitCode != 4 || !strings.Contains(r.Output, "setup broke") {
		t.Fatalf("fail: %+v", r)
	}
	r = Run(context.Background(), Command{Argv: script("hang"), Dir: dir, Timeout: 300 * time.Millisecond})
	if r.State != "timed_out" || r.ExitCode != nil || !strings.Contains(r.Output, "killed after 300ms") {
		t.Fatalf("timeout: %+v", r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if r := Run(ctx, Command{Argv: script("hang"), Dir: dir, Timeout: time.Minute}); r.State != "error" || !strings.Contains(r.Output, "cancelled") {
		t.Fatalf("cancel: %+v", r)
	}
	r = Run(context.Background(), Command{Argv: []string{filepath.Join(dir, "no-such-tool")}, Dir: dir, Timeout: time.Minute})
	if r.State != "error" || r.ExitCode != nil || r.Output == "" {
		t.Fatalf("missing: %+v", r)
	}
}

func TestTailKeepsTheEnd(t *testing.T) {
	out := &tail{limit: 4}
	out.Write([]byte("abc"))
	out.Write([]byte("def"))
	if out.String() != "cdef" {
		t.Fatalf("%q", out.String())
	}
}
