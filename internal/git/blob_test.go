package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBlobIDsMatchGit(t *testing.T) {
	repo := newRepo(t)
	must(t, os.MkdirAll(filepath.Join(repo, "dir"), 0o700))
	write(t, filepath.Join(repo, "dir", "a.txt"), "one\r\ntwo\n")
	write(t, filepath.Join(repo, "bin"), "\x00\x01")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "files")
	// A filter must not run.
	marker := filepath.Join(t.TempDir(), "ran")
	git(t, repo, "config", "filter.tool.clean", "echo ran > '"+filepath.ToSlash(marker)+"'")
	write(t, filepath.Join(repo, ".gitattributes"), "* filter=tool\n")

	ids, err := BlobIDs(ctx, repo, []string{"dir/a.txt", "bin", "missing.txt", "dir/missing/x"})
	if err != nil {
		t.Fatal(err)
	}
	// Of the bytes on disk: with core.autocrlf the committed blob differs.
	want := []string{
		strings.TrimSpace(git(t, repo, "hash-object", "--no-filters", "dir/a.txt")),
		strings.TrimSpace(git(t, repo, "hash-object", "--no-filters", "bin")), "", "",
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("id %d: %q, want %q", i, ids[i], want[i])
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a filter ran")
	}

	write(t, filepath.Join(repo, "dir", "a.txt"), "one\r\ntwo!\n")
	if again, _ := BlobIDs(ctx, repo, []string{"dir/a.txt"}); again[0] == ids[0] {
		t.Fatal("an edit kept the ID")
	}
	if _, err := BlobIDs(ctx, repo, []string{"../outside"}); err == nil {
		t.Error("hashed a path outside the worktree")
	}
	// A file replaced by a directory (or a submodule) has no blob: it reads
	// as gone, rather than failing every other path's status.
	if ids, err := BlobIDs(ctx, repo, []string{"dir"}); err != nil || ids[0] != "" {
		t.Errorf("directory: %q %v", ids, err)
	}
}

func TestBlobIDOfASymlinkIsItsTarget(t *testing.T) {
	repo := newRepo(t)
	if err := os.Symlink("../../etc/passwd", filepath.Join(repo, "link")); err != nil {
		t.Skip("cannot create symbolic links:", err)
	}
	git(t, repo, "add", "link")
	git(t, repo, "commit", "-q", "-m", "link")
	ids, err := BlobIDs(ctx, repo, []string{"link"})
	if err != nil || ids[0] != strings.TrimSpace(git(t, repo, "rev-parse", "HEAD:link")) {
		t.Fatalf("%v %v", ids, err)
	}
}
