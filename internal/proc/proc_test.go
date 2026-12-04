package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// The test binary re-executes itself in these roles to build real process trees.
const roleEnv, heartbeatEnv = "NARBY_PROC_ROLE", "NARBY_PROC_HEARTBEAT"

func TestMain(m *testing.M) {
	switch os.Getenv(roleEnv) {
	case "":
		os.Exit(m.Run())
	case "child": // writes an increasing counter until killed
		for i := 1; ; i++ {
			_ = os.WriteFile(os.Getenv(heartbeatEnv), []byte(strconv.Itoa(i)), 0o600)
			time.Sleep(50 * time.Millisecond)
		}
	case "parent": // spawns a child and waits forever
		_ = helper("child").Start()
		time.Sleep(time.Hour)
	case "parent-exit": // spawns a child and exits immediately
		_ = helper("child").Start()
		os.Exit(0)
	case "owner": // owns a tree through proc.Start, then waits to be killed
		if _, err := Start(helper("parent")); err != nil {
			os.Exit(2)
		}
		time.Sleep(time.Hour)
	}
}

func helper(role string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), roleEnv+"="+role)
	return cmd
}

func heartbeat(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "heartbeat")
	t.Setenv(heartbeatEnv, path)
	return path
}

func readBeat(path string) int {
	data, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(string(data))
	return n
}

func waitBeating(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if readBeat(path) > 1 {
			return
		}
	}
	t.Fatal("grandchild never started writing")
}

func assertStopped(t *testing.T, path string) {
	t.Helper()
	time.Sleep(300 * time.Millisecond) // allow termination to complete
	before := readBeat(path)
	time.Sleep(500 * time.Millisecond)
	if after := readBeat(path); after != before {
		t.Fatalf("a descendant is still writing: %d -> %d", before, after)
	}
}

func TestKillStopsWholeTree(t *testing.T) {
	path := heartbeat(t)
	tree, err := Start(helper("parent"))
	if err != nil {
		t.Fatal(err)
	}
	waitBeating(t, path)
	if err := tree.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = tree.Wait()
	assertStopped(t, path)
	if err := tree.Kill(); err != nil {
		t.Fatalf("kill after wait: %v", err)
	}
}

func TestWaitKillsDescendantsOfExitedLeader(t *testing.T) {
	path := heartbeat(t)
	tree, err := Start(helper("parent-exit"))
	if err != nil {
		t.Fatal(err)
	}
	waitBeating(t, path)
	if err := tree.Wait(); err != nil {
		t.Fatal(err)
	}
	assertStopped(t, path)
}

func TestOwnerDeathKillsTree(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("owner-death cleanup is implemented with Windows Job Objects only")
	}
	path := heartbeat(t)
	owner := helper("owner")
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	waitBeating(t, path)
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = owner.Wait()
	assertStopped(t, path)
}
