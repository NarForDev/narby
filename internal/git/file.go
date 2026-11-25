package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// gitShortName matches the 8.3 short names Windows gives .git, such as GIT~1.
var gitShortName = regexp.MustCompile(`(?i)^git~[0-9]+$`)

// GitPath reports whether the slash-separated path p has a step that is
// .git, in any case, or a name Windows opens as .git: .git with trailing dots
// or spaces (".git.") or its 8.3 short name ("GIT~1").
func GitPath(p string) bool {
	for _, step := range strings.Split(p, "/") {
		if strings.EqualFold(strings.TrimRight(step, ". "), ".git") || gitShortName.MatchString(step) {
			return true
		}
	}
	return false
}

// CommitFile returns the content and blob ID of path, relative to the
// repository root and slash-separated, in commit. The content is the blob as
// stored: no filters or attributes are applied. A path that commit does not
// have as a file is fs.ErrNotExist.
func CommitFile(ctx context.Context, dir, commit, path string) ([]byte, string, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--verify", "--quiet", "--end-of-options", commit+":"+path)
	if exitCode(err) == 1 {
		return nil, "", fmt.Errorf("%s at %s: %w", path, commit, fs.ErrNotExist)
	}
	if err != nil {
		return nil, "", err
	}
	id := strings.TrimSpace(out)
	kind, err := Run(ctx, dir, DefaultTimeout, "cat-file", "-t", id)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(kind) != "blob" {
		return nil, "", fmt.Errorf("%s at %s is not a file: %w", path, commit, fs.ErrNotExist)
	}
	data, err := Run(ctx, dir, DefaultTimeout, "cat-file", "blob", id)
	return []byte(data), id, err
}

// WorktreeFile returns the content and blob ID of the regular file path,
// relative to dir and slash-separated, in dir's working tree. It is opened
// through os.Root, so links cannot lead it outside dir; a symbolic link is
// not a file here. A missing file is fs.ErrNotExist.
func WorktreeFile(ctx context.Context, dir, path string) ([]byte, string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	name := filepath.FromSlash(path)
	info, err := root.Lstat(name)
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%s is not a regular file: %w", path, fs.ErrNotExist)
	}
	if info.Size() > maxStdout {
		return nil, "", fmt.Errorf("%s is larger than %d bytes", path, maxStdout)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxStdout+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxStdout {
		return nil, "", errors.New(path + " grew while it was read")
	}
	ids, err := BlobIDs(ctx, dir, []string{path})
	if err != nil {
		return nil, "", err
	}
	return data, ids[0], nil
}
