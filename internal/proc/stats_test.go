package proc

import (
	"os"
	"slices"
	"testing"
)

func TestDescendantsFollowsParentsAndSurvivesCycles(t *testing.T) {
	all := []Info{
		{PID: 1, PPID: 0},
		{PID: 10, PPID: 13}, // its parent id was reused by its own descendant: a cycle
		{PID: 11, PPID: 10}, {PID: 12, PPID: 11}, {PID: 13, PPID: 12},
		{PID: 20, PPID: 1},    // not under 10
		{PID: 30, PPID: 30},   // its own parent
		{PID: 40, PPID: 9999}, // orphan
	}
	var pids []int
	for _, p := range descendants(all, 10) {
		pids = append(pids, p.PID)
	}
	if !slices.Equal(pids, []int{10, 11, 12, 13}) {
		t.Fatalf("descendants of 10: %v", pids)
	}
	if got := descendants(all, 77); got != nil {
		t.Fatalf("unknown root: %v", got)
	}
}

func TestInspectReportsTheProcessTree(t *testing.T) {
	beat := heartbeat(t)
	tree, err := Start(helper("parent"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tree.Kill(); tree.Wait() })
	waitBeating(t, beat)

	infos, err := Inspect(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) < 3 || infos[0].PID != os.Getpid() {
		t.Fatalf("expected this process, its child and grandchild: %+v", infos)
	}
	parent := tree.cmd.Process.Pid
	var grandchild bool
	for _, p := range infos[1:] {
		grandchild = grandchild || p.PPID == parent
	}
	if !slices.ContainsFunc(infos, func(p Info) bool { return p.PID == parent }) || !grandchild {
		t.Fatalf("parent %d or its child missing: %+v", parent, infos)
	}
	if self := infos[0]; self.Memory == 0 || self.Name == "" {
		t.Fatalf("no usage reported for this process: %+v", self)
	}
}
