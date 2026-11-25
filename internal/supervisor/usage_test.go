package supervisor

import (
	"strings"
	"testing"
)

func TestUsageOfAMissingTaskNamesIt(t *testing.T) {
	dir := stateDir(t)
	serveWithModels(t, dir)
	var rows []any
	must(t, call(t, dir, "usage", usageParams{}, &rows))
	if err := call(t, dir, "usage", usageParams{Task: 99}, nil); errCode(err) != "not_found" || !strings.Contains(err.Error(), "task 99") {
		t.Fatalf("usage of a missing task: %v", err)
	}
}
