package supervisor

import (
	"os"
	"syscall"
)

// holdDir opens dir without sharing delete, so until the handle is closed
// the directory, and the directories above it, cannot be renamed, deleted or
// replaced with a junction.
func holdDir(dir string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	return os.NewFile(uintptr(h), dir), nil
}
