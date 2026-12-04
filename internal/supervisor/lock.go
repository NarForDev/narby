package supervisor

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

var errLocked = errors.New("instance lock is held")

// instanceLock is an OS file lock: the OS releases it when the process exits,
// however it exits, so a crashed supervisor never blocks the next one.
type instanceLock struct{ file *os.File }

func lockInstance(path string) (*instanceLock, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(file); err != nil {
		file.Close()
		return nil, err
	}
	return &instanceLock{file: file}, nil
}

// writePID records the owner so `narby supervisor stop --force` can find it.
func (l *instanceLock) writePID(pid int) error {
	if err := l.file.Truncate(0); err != nil {
		return err
	}
	_, err := l.file.WriteAt([]byte(strconv.Itoa(pid)), 0)
	return err
}

func (l *instanceLock) release() {
	unlockFile(l.file)
	l.file.Close()
}

func readLockPID(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}
