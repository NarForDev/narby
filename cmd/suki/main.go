package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/NarForDev/suki/internal/cli"
	"github.com/NarForDev/suki/internal/transcript"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := cli.NewCommand(version).ExecuteContext(ctx); err != nil {
		if !closedOutput(err) {
			// Errors can carry git's or an agent's text, escape sequences included.
			fmt.Fprintln(os.Stderr, "suki:", transcript.Clean(err.Error()))
		}
		os.Exit(cli.ExitCode(err))
	}
}

// closedOutput reports whether err is a write to standard output or error
// after the reader closed it, as `suki status | head -1` does. There is
// nobody left to tell.
func closedOutput(err error) bool {
	var pathErr *fs.PathError
	var errno syscall.Errno
	if !errors.As(err, &pathErr) || (pathErr.Path != os.Stdout.Name() && pathErr.Path != os.Stderr.Name()) || !errors.As(err, &errno) {
		return false
	}
	// 109 and 232 are Windows' ERROR_BROKEN_PIPE and ERROR_NO_DATA ("The pipe
	// is being closed"); Unix stops the process with SIGPIPE instead.
	return errno == syscall.EPIPE || runtime.GOOS == "windows" && (errno == 109 || errno == 232)
}
