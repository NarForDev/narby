package git

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommitAndWorktreeFiles(t *testing.T) {
	repo := newRepo(t)
	must(t, os.MkdirAll(filepath.Join(repo, "dir"), 0o700))
	write(t, filepath.Join(repo, "dir", "a.txt"), "one\ntwo\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "files")
	commit := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, "dir", "a.txt"), "one\nTWO\n")

	data, blob, err := CommitFile(ctx, repo, commit, "dir/a.txt")
	if err != nil || string(data) != "one\ntwo\n" || blob != strings.TrimSpace(git(t, repo, "rev-parse", commit+":dir/a.txt")) {
		t.Fatalf("at commit: %q %s %v", data, blob, err)
	}
	data, blob, err = WorktreeFile(ctx, repo, "dir/a.txt")
	if err != nil || string(data) != "one\nTWO\n" || blob != strings.TrimSpace(git(t, repo, "hash-object", "--no-filters", "dir/a.txt")) {
		t.Fatalf("in the worktree: %q %s %v", data, blob, err)
	}
	for _, path := range []string{"missing.txt", "dir"} {
		if _, _, err := CommitFile(ctx, repo, commit, path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s at commit: %v", path, err)
		}
		if _, _, err := WorktreeFile(ctx, repo, path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s in the worktree: %v", path, err)
		}
	}
	if _, _, err := WorktreeFile(ctx, repo, "../outside"); err == nil {
		t.Error("read a file outside the worktree")
	}
}
