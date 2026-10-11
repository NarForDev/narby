package supervisor

import (
	"os"
	"path/filepath"
	"testing"
)

// TestHeldDirCannotBeReplaced: while a script runs in a directory, the
// directory and those above it cannot be renamed, so neither can be
// replaced with a junction leading out of the worktree.
func TestHeldDirCannotBeReplaced(t *testing.T) {
	wt := t.TempDir()
	sub := filepath.Join(wt, "sub", "deep")
	must(t, os.MkdirAll(sub, 0o755))
	held, err := holdDir(sub)
	must(t, err)
	if err := os.Rename(sub, sub+"-moved"); err == nil {
		t.Fatal("renamed the held directory")
	}
	if err := os.Rename(filepath.Join(wt, "sub"), filepath.Join(wt, "sub-moved")); err == nil {
		t.Fatal("renamed the directory above the held one")
	}
	if err := os.Remove(sub); err == nil {
		t.Fatal("deleted the held directory")
	}
	if f, err := os.Create(filepath.Join(sub, "file")); err != nil { // the script can still work in it
		t.Fatalf("write in the held directory: %v", err)
	} else {
		f.Close()
	}
	must(t, held.Close())
	must(t, os.Rename(sub, sub+"-moved"))
}
