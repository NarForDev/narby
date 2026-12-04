package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestChecksAndTheirRuns(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, taskID := newTask(t, s)
	test, err := s.AddCheck(p.ID, "test", []string{"go", "test", "./..."}, 600000, now)
	must(t, err)
	_, err = s.AddCheck(p.ID, "build", []string{"go", "build", "./..."}, 60000, now)
	must(t, err)
	if _, err := s.AddCheck(p.ID, "test", []string{"x"}, 1, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err := s.AddCheck(999, "test", []string{"x"}, 1, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing repo: %v", err)
	}
	checks, err := s.Checks(p.ID)
	if err != nil || len(checks) != 2 || checks[0].Name != "build" || !slices.Equal(checks[1].Argv, test.Argv) || checks[1].TimeoutMS != 600000 {
		t.Fatalf("checks: %+v %v", checks, err)
	}
	if got, err := s.Check(test.ID); err != nil || got.Name != "test" {
		t.Fatalf("check: %+v %v", got, err)
	}

	exit := 1
	for _, state := range []string{"failed", "passed"} {
		_, err := s.AddCheckRun(CheckRun{CheckID: test.ID, TaskID: taskID, State: state, ExitCode: &exit, Output: state, Fingerprint: "f", StartedAt: now, DurationMS: 5})
		must(t, err)
	}
	runs, err := s.LatestCheckRuns(taskID)
	if err != nil || len(runs) != 1 || runs[0].State != "passed" || runs[0].CheckName != "test" || *runs[0].ExitCode != 1 || runs[0].DurationMS != 5 {
		t.Fatalf("latest runs: %+v %v", runs, err)
	}

	must(t, s.RemoveCheck(test.ID))
	if err := s.RemoveCheck(test.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
	if runs, _ := s.LatestCheckRuns(taskID); len(runs) != 0 {
		t.Fatalf("runs outlived their check: %+v", runs)
	}
	if _, err := s.Check(test.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed check: %v", err)
	}
}
