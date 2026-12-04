//go:build unix

package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStateDirPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "narby")
	if err := ensureStateDir(dir); err != nil {
		t.Fatalf("fresh state dir: %v", err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("fresh state dir: %v %v, want mode 0700", info, err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkStateDir(dir); err != nil {
		t.Fatalf("read-only for others refused: %v", err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkStateDir(dir); err == nil || !strings.Contains(err.Error(), "writable by other users") {
		t.Fatalf("check = %v, want a refusal", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := checkStateDir(link); err == nil {
		t.Fatal("a symbolic link was accepted")
	}
}
