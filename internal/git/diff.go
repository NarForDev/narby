package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	return DiffWorktree(ctx, dir, base, base, patch)
}

// DiffWorktree is DiffSince with attributes read from the commit attrs
// rather than base, for a base the worktree's author could have committed.
func DiffWorktree(ctx context.Context, dir, base, attrs string, patch bool) (Diff, error) {
	var d Diff
	err := worktreeDiff(ctx, dir, attrs, func(opts options, diff []string) error {
		return d.collect(ctx, dir, opts, diff, []string{base}, patch)
	})
	return d, err
}

// DiffCommits compares commit from with commit to. Attributes are read from
// the commit attrs, so a .gitattributes in either cannot hide content.
func DiffCommits(ctx context.Context, dir, from, to, attrs string, patch bool) (Diff, error) {
	var d Diff
	err := d.collect(ctx, dir, options{}, slices.Concat(guard(attrs), diffArgs), []string{from, to}, patch)
	return d, err
}

// Parent returns the first parent of commit, or the empty tree for a root
// commit, so that diffing it with commit shows the commit's own changes.
func Parent(ctx context.Context, dir, commit string) (string, error) {
	parent, err := ResolveCommit(ctx, dir, commit+"^1")
	if !errors.Is(err, ErrNoCommit) {
		return parent, err
	}
	if _, err := ResolveCommit(ctx, dir, commit); err != nil {
		return "", err
	}
	// The empty tree's ID depends on the repository's hash function.
	tree, _, err := run(ctx, dir, DefaultTimeout, options{stdin: strings.NewReader("")}, "hash-object", "-t", "tree", "--stdin")
	return strings.TrimSpace(tree), err
}

// diffArgs start a git diff whose output the compared content cannot
// change: no external diff tools, textconv or renames.
var diffArgs = []string{"diff", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=none"}

// guard reads attributes from the commit attrs, so a .gitattributes the
// agent wrote cannot hide a file's content ("-diff") or name a filter
// program, and disables fsmonitor, which runs a program on every command.
func guard(attrs string) []string {
	return []string{"--attr-source=" + attrs, "-c", "core.fsmonitor=false"}
}

// collect fills d from the git diff command diff of revs.
func (d *Diff) collect(ctx context.Context, dir string, opts options, diff, revs []string, patch bool) error {
	stat, _, err := run(ctx, dir, DefaultTimeout, opts, slices.Concat(diff, []string{"--numstat", "-z"}, revs, []string{"--"})...)
	if err != nil {
		return err
	}
	if d.Files, err = parseNumstat(stat); err != nil || !patch {
		return err
	}
	opts.truncate = true
	d.Patch, d.Truncated, err = run(ctx, dir, DefaultTimeout, opts, slices.Concat(diff, revs, []string{"--"})...)
	return err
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
	safe := guard(attrs)

	untracked, err := Run(ctx, dir, DefaultTimeout, slices.Concat(safe, []string{"ls-files", "--others", "--exclude-standard", "-z"})...)
	if err != nil {
		return err
	}
	if untracked != "" {
		add := opts
		add.stdin = strings.NewReader(untracked)
		if _, _, err := run(ctx, dir, DefaultTimeout, add, slices.Concat(safe, []string{"add", "--intent-to-add", "--pathspec-from-file=-", "--pathspec-file-nul"})...); err != nil {
			return err
		}
	}
	return fn(opts, slices.Concat(safe, diffArgs))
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
	f, err := os.CreateTemp("", "narby-index-*")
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
