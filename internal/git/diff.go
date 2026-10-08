package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// FileStat is one changed file. Binary files have no line counts.
type FileStat struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
}

// Diff is what changed in a working tree since a commit.
type Diff struct {
	Files     []FileStat `json:"files"`
	Patch     string     `json:"patch,omitempty"`
	Truncated bool       `json:"truncated,omitempty"` // Patch was cut at maxStdout
}

// DiffSince compares dir's working tree with base: committed and uncommitted
// changes, and untracked files that are not ignored, which appear as new
// files. With patch false only Files is set. See worktreeDiff for how the
// worktree is kept from changing what is shown.
func DiffSince(ctx context.Context, dir, base string, patch bool) (Diff, error) {
	var d Diff
	err := worktreeDiff(ctx, dir, base, func(opts options, diff []string) error {
		stat, _, err := run(ctx, dir, DefaultTimeout, opts, slices.Concat(diff, []string{"--numstat", "-z", base, "--"})...)
		if err != nil {
			return err
		}
		if d.Files, err = parseNumstat(stat); err != nil || !patch {
			return err
		}
		opts.truncate = true
		d.Patch, d.Truncated, err = run(ctx, dir, DefaultTimeout, opts, slices.Concat(diff, []string{base, "--"})...)
		return err
	})
	return d, err
}

// Fingerprint identifies the content of dir's working tree: its HEAD and
// every change from it, untracked files included. It changes when anything a
// check could see changes, except ignored files.
func Fingerprint(ctx context.Context, dir string) (string, error) {
	head, err := ResolveCommit(ctx, dir, "HEAD")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	err = worktreeDiff(ctx, dir, head, func(opts options, diff []string) error {
		opts.stdout = h
		_, _, err := run(ctx, dir, DefaultTimeout, opts, slices.Concat(diff, []string{"--binary", "--full-index", head, "--"})...)
		return err
	})
	return head + ":" + hex.EncodeToString(h.Sum(nil)), err
}

// worktreeDiff calls fn with the options and leading arguments of a git diff
// of dir's working tree that shows untracked files as new.
//
// Untracked files are marked intent-to-add in a copy of the index, so the
// repository's own index is never changed. The worktree's content must not
// change what is shown or run programs: attributes are read from the commit
// attrs, and external diff tools, textconv and fsmonitor are disabled.
// Needs git 2.40.
func worktreeDiff(ctx context.Context, dir, attrs string, fn func(opts options, diff []string) error) error {
	index, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	temp, err := copyIndex(strings.TrimSpace(index))
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	opts := options{env: []string{"GIT_INDEX_FILE=" + temp}}
	// A .gitattributes the agent wrote must not hide a file's content
	// ("-diff") or name a filter program. fsmonitor runs a program on every
	// command.
	guard := []string{"--attr-source=" + attrs, "-c", "core.fsmonitor=false"}

	untracked, err := Run(ctx, dir, DefaultTimeout, slices.Concat(guard, []string{"ls-files", "--others", "--exclude-standard", "-z"})...)
	if err != nil {
		return err
	}
	if untracked != "" {
		add := opts
		add.stdin = strings.NewReader(untracked)
		if _, _, err := run(ctx, dir, DefaultTimeout, add, slices.Concat(guard, []string{"add", "--intent-to-add", "--pathspec-from-file=-", "--pathspec-file-nul"})...); err != nil {
			return err
		}
	}
	return fn(opts, slices.Concat(guard, []string{"diff", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=none"}))
}

// copyIndex copies the index at path to a temporary file with the same
// modification time. Git trusts an entry's cached size and mtime only if the
// entry is older than the index file; otherwise ("racily clean") it compares
// content. A copy with a newer mtime would make git trust stale entries and
// miss a same-size edit made within the timestamp resolution of the last.
func copyIndex(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("read index: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read index: %w", err)
	}
	f, err := os.CreateTemp("", "suki-index-*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chtimes(f.Name(), info.ModTime(), info.ModTime())
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return filepath.Clean(f.Name()), nil
}

// parseNumstat reads `git diff --numstat -z` without renames: one
// "added<TAB>deleted<TAB>path" record per file, NUL-terminated, with "-" for
// the counts of a binary file.
func parseNumstat(out string) ([]FileStat, error) {
	files := []FileStat{}
	for _, record := range strings.Split(out, "\x00") {
		if record == "" {
			continue
		}
		parts := strings.SplitN(record, "\t", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("unexpected numstat record %q", record)
		}
		f := FileStat{Path: parts[2], Binary: parts[0] == "-"}
		if !f.Binary {
			var errA, errD error
			f.Added, errA = strconv.Atoi(parts[0])
			f.Deleted, errD = strconv.Atoi(parts[1])
			if errA != nil || errD != nil {
				return nil, fmt.Errorf("unexpected numstat record %q", record)
			}
		}
		files = append(files, f)
	}
	return files, nil
}
