package scripts

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBatchFileArgumentsCannotInjectCommands: cmd.exe runs .bat and .cmd
// files, so arguments it would interpret are refused; plain ones still run.
func TestBatchFileArgumentsCannotInjectCommands(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "t.bat"), []byte("@echo off\r\necho hello %~1\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, exe := range []string{filepath.Join(dir, "t.bat"), `.\t`} { // .\t gains .bat when started
		r := Run(context.Background(), Command{Argv: []string{exe, `x" & echo INJECTED & "`}, Dir: dir, Env: os.Environ(), Timeout: time.Minute})
		if r.State != "error" || !strings.Contains(r.Output, "refusing") || r.ExitCode != nil {
			t.Fatalf("%s with a malicious argument: %+v", exe, r)
		}
		r = Run(context.Background(), Command{Argv: []string{exe, "world"}, Dir: dir, Env: os.Environ(), Timeout: time.Minute})
		if r.State != "passed" || !strings.Contains(r.Output, "hello world") {
			t.Fatalf("%s with a plain argument: %+v", exe, r)
		}
	}
}
