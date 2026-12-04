package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"testing"
)

func TestClosedOutputIsOnlyAWriteToAClosedStdoutOrStderr(t *testing.T) {
	write := func(path string, errno syscall.Errno) error {
		return fmt.Errorf("print: %w", &fs.PathError{Op: "write", Path: path, Err: errno})
	}
	for err, want := range map[error]bool{
		write(os.Stdout.Name(), syscall.EPIPE):       true,
		write(os.Stderr.Name(), syscall.EPIPE):       true,
		write("/tmp/out.txt", syscall.EPIPE):         false, // a file, not the reader of a pipe
		write(os.Stdout.Name(), syscall.EACCES):      false,
		errors.New("write /dev/stdout: broken pipe"): false,
	} {
		if got := closedOutput(err); got != want {
			t.Errorf("closedOutput(%v) = %v, want %v", err, got, want)
		}
	}
}
