package git

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// BlobIDs returns the blob ID of each path's content in dir's working tree,
// as `git hash-object --no-filters` computes it, or "" for a path that does
// not exist or is not a file, such as a directory. A symbolic link's content
// is its target, as git stores it.
// Paths are relative to dir, slash-separated, and cannot leave it. No
// program runs: attributes and filters are not read.
func BlobIDs(ctx context.Context, dir string, paths []string) ([]string, error) {
	format, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	newHash := sha1.New
	switch strings.TrimSpace(format) {
	case "sha1":
	case "sha256":
		newHash = sha256.New
	default:
		return nil, fmt.Errorf("unsupported object format %q", strings.TrimSpace(format))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	ids := make([]string, len(paths))
	for i, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if ids[i], err = blobID(root, filepath.FromSlash(path), newHash()); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func blobID(root *os.Root, name string, h hash.Hash) (string, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := root.Readlink(name)
		if err != nil {
			return "", err
		}
		target = filepath.ToSlash(target) // as Git for Windows stores it
		fmt.Fprintf(h, "blob %d\x00%s", len(target), target)
	case info.Mode().IsRegular():
		f, err := root.Open(name)
		if err != nil {
			return "", err
		}
		defer f.Close()
		// The size of the file opened, not the one stat saw: it may have changed.
		if info, err = f.Stat(); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "blob %d\x00", info.Size())
		n, err := io.Copy(h, io.LimitReader(f, info.Size()))
		if err != nil {
			return "", err
		}
		if n != info.Size() {
			return "", fmt.Errorf("%s changed while it was read", filepath.ToSlash(name))
		}
	default:
		return "", nil // a directory or submodule: no file content here
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
