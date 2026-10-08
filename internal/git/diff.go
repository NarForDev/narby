package git

import (
	"context"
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
// files. With patch false only Files is set.
//
// Untracked files are marked intent-to-add in a copy of the index, so the
// repository's own index is never changed. The worktree's content must not
// change what is shown or run programs: attributes are read from base, and
// external diff tools, textconv and fsmonitor are disabled. Needs git 2.40.
func DiffSince(ctx context.Context, dir, base string, patch bool) (Diff, error) {
	index, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return Diff{}, err
	}
	temp, err := copyIndex(strings.TrimSpace(index))
	if err != nil {
		return Diff{}, err
	}
	defer os.Remove(temp)
	opts := options{env: []string{"GIT_INDEX_FILE=" + temp}}
	// Attributes come from base, not the worktree: a .gitattributes the agent
	// wrote must not hide a file's content ("-diff") or name a filter program.
	// fsmonitor would run a program on every command.
	guard := []string{"--attr-source=" + base, "-c", "core.fsmonitor=false"}

	untracked, err := Run(ctx, dir, DefaultTimeout, slices.Concat(guard, []string{"ls-files", "--others", "--exclude-standard", "-z"})...)
	if err != nil {
		return Diff{}, err
	}
	if untracked != "" {
		add := opts
		add.stdin = strings.NewReader(untracked)
		if _, _, err := run(ctx, dir, DefaultTimeout, add, slices.Concat(guard, []string{"add", "--intent-to-add", "--pathspec-from-file=-", "--pathspec-file-nul"})...); err != nil {
			return Diff{}, err
		}
	}

	diff := slices.Concat(guard, []string{"diff", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=none"})
	stat, _, err := run(ctx, dir, DefaultTimeout, opts, slices.Concat(diff, []string{"--numstat", "-z", base, "--"})...)
	if err != nil {
		return Diff{}, err
	}
	var d Diff
	if d.Files, err = parseNumstat(stat); err != nil || !patch {
		return d, err
	}
	opts.truncate = true
	d.Patch, d.Truncated, err = run(ctx, dir, DefaultTimeout, opts, slices.Concat(diff, []string{base, "--"})...)
	return d, err
}

func copyIndex(path string) (string, error) {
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
