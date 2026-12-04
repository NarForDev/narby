package checks

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const marker = "narby-fake-check"

// TestMain makes the test binary a check when started with marker:
// `<binary> narby-fake-check <action>`.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == marker {
		os.Exit(fake(os.Args[2]))
	}
	os.Exit(m.Run())
}

func fake(action string) int {
	switch action {
	case "pass":
		wd, _ := os.Getwd()
		fmt.Println("ok in", filepath.Base(wd))
		return 0
	case "fail":
		fmt.Fprintln(os.Stderr, "FAIL: TestLogin")
		return 3
	case "flood":
		for range 10000 {
			fmt.Println(strings.Repeat("x", 99))
		}
		fmt.Println("the end")
		return 0
	case "hang":
		time.Sleep(time.Minute)
	case "orphan": // leaves a child holding stdout open, then exits
		child := exec.Command(os.Args[0], marker, "hang")
		child.Stdout = os.Stdout
		_ = child.Start()
		return 0
	}
	return 2
}

func check(action string) []string { return []string{os.Args[0], marker, action} }

func TestRunReportsOutcomes(t *testing.T) {
	dir := t.TempDir()
	r := Run(context.Background(), dir, check("pass"), time.Minute)
	if r.State != "passed" || *r.ExitCode != 0 || r.Output != "ok in "+filepath.Base(dir)+"\n" {
		t.Fatalf("pass: %+v", r)
	}
	r = Run(context.Background(), dir, check("fail"), time.Minute)
	if r.State != "failed" || *r.ExitCode != 3 || !strings.Contains(r.Output, "FAIL: TestLogin") {
		t.Fatalf("fail: %+v", r)
	}
	r = Run(context.Background(), dir, []string{filepath.Join(dir, "no-such-tool")}, time.Minute)
	if r.State != "error" || r.ExitCode != nil || r.Output == "" {
		t.Fatalf("missing tool: %+v", r)
	}
}

func TestRunKeepsTheEndOfLongOutput(t *testing.T) {
	r := Run(context.Background(), t.TempDir(), check("flood"), time.Minute)
	if r.State != "passed" || len(r.Output) != MaxOutput || !strings.HasSuffix(r.Output, "the end\n") {
		t.Fatalf("%s: %d bytes, ends %q", r.State, len(r.Output), r.Output[len(r.Output)-20:])
	}
}

func TestRunKillsOnTimeoutAndCancel(t *testing.T) {
	start := time.Now()
	r := Run(context.Background(), t.TempDir(), check("hang"), 300*time.Millisecond)
	if r.State != "timed_out" || r.ExitCode != nil || !strings.Contains(r.Output, "killed after 300ms") || time.Since(start) > 20*time.Second {
		t.Fatalf("timeout: %+v after %s", r, time.Since(start))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if r := Run(ctx, t.TempDir(), check("hang"), time.Minute); r.State != "error" || !strings.Contains(r.Output, "cancelled") {
		t.Fatalf("cancel: %+v", r)
	}
}

func TestRunDoesNotWaitForBackgroundProcesses(t *testing.T) {
	start := time.Now()
	r := Run(context.Background(), t.TempDir(), check("orphan"), time.Minute)
	if r.State != "passed" || time.Since(start) > 20*time.Second {
		t.Fatalf("orphan: %+v after %s", r, time.Since(start))
	}
}
