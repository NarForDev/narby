//go:build unix

package supervisor

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// checkStateDir refuses a state directory that is not a directory of the
// current user's (a symbolic link included), or that others can write to. A
// directory that does not exist passes.
func checkStateDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("state directory %s is not a directory (a symbolic link is not accepted); set NARBY_STATE_DIR to a private directory", dir)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("state directory %s is owned by uid %d, not by you (uid %d), so its owner can control the supervisor; set NARBY_STATE_DIR to a private directory",
			dir, st.Uid, os.Getuid())
	}
	if perm := info.Mode().Perm(); perm&0o022 != 0 {
		return fmt.Errorf("state directory %s is writable by other users (mode %04o), so they can control the supervisor; run chmod go-w %q or set NARBY_STATE_DIR to a private directory",
			dir, perm, dir)
	}
	return nil
}

// restrictNewStateDir makes a state directory Narby just created private,
// whatever the umask.
func restrictNewStateDir(dir string) error { return os.Chmod(dir, 0o700) }

// restrictSocket limits the socket file to the current user.
func restrictSocket(path string) error { return os.Chmod(path, 0o600) }
