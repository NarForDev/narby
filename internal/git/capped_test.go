package git

import (
	"io"
	"strings"
	"testing"
)

// os/exec copies a command's output with io.Copy, which bypasses Write when
// the destination also implements io.ReaderFrom. The limit must still hold.
func TestCappedEnforcesLimitThroughIOCopy(t *testing.T) {
	out := &capped{limit: 10}
	n, err := io.Copy(out, strings.NewReader(strings.Repeat("x", 25)))
	if err != nil || n != 25 {
		t.Fatalf("copy: n=%d err=%v (excess must be drained, not refused)", n, err)
	}
	if !out.exceeded || out.String() != strings.Repeat("x", 10) {
		t.Fatalf("exceeded=%v kept=%q", out.exceeded, out.String())
	}
	if _, ok := any(out).(io.ReaderFrom); ok {
		t.Fatal("capped exposes ReadFrom, which bypasses the limit")
	}
}
