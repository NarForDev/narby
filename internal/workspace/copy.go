package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NarForDev/suki/internal/git"
)

// MaxCopySize bounds one file copied into a worktree.
const MaxCopySize = 64 << 20

// CopyFile is a file the repository's checkout gives each new worktree.
type CopyFile struct {
	Path string      `json:"path"` // slash-separated, relative to the repository
	Size int64       `json:"size"`
	Mode fs.FileMode `json:"mode"` // permission bits
}

// CopySkip is a file a pattern found that is not copied, and why.
type CopySkip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// CopyPlan is what copying would do now.
type CopyPlan struct {
	Files   []CopyFile `json:"files"`
	Skipped []CopySkip `json:"skipped"`
	Missing []string   `json:"missing"` // patterns that found nothing
}

// CopyResult is what a copy did. A file already in the worktree is left as
// it is, unless forced.
type CopyResult struct {
	Copied   []string `json:"copied"`
	Existing []string `json:"existing"`
}

// PlanCopy finds the files patterns (checked by config) name in the
// repository's checkout at repo. Only regular files that git does not track
// are copied: a tracked file is in the worktree already, and links,
// directories and files in .git are skipped.
func PlanCopy(ctx context.Context, repo string, patterns []string) (CopyPlan, error) {
	plan := CopyPlan{Files: []CopyFile{}, Skipped: []CopySkip{}, Missing: []string{}}
	if len(patterns) == 0 {
		return plan, nil
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return plan, err
	}
	defer root.Close()
	seen := map[string]bool{}
	var found []CopyFile
	for _, pattern := range patterns {
		// fs.Glob reads through root, so it cannot leave the repository.
		matches, err := fs.Glob(root.FS(), pattern)
		if err != nil {
			return plan, fmt.Errorf("copy %q: %w", pattern, err)
		}
		if len(matches) == 0 {
			// A plain path fs.Glob cannot stat may still be there: as a link
			// out of the repository, or under one. Say so, not "missing".
			if _, err := root.Lstat(filepath.FromSlash(pattern)); !strings.ContainsAny(pattern, `*?[\`) && !errors.Is(err, fs.ErrNotExist) {
				matches = []string{pattern}
			} else {
				plan.Missing = append(plan.Missing, pattern)
			}
		}
		for _, m := range matches {
			if seen[m] {
				continue
			}
			seen[m] = true
			if first, _, _ := strings.Cut(m, "/"); strings.EqualFold(first, ".git") {
				plan.Skipped = append(plan.Skipped, CopySkip{m, "in .git"})
				continue
			}
			info, err := root.Lstat(filepath.FromSlash(m))
			switch {
			case err != nil:
				plan.Skipped = append(plan.Skipped, CopySkip{m, "leads outside the repository"})
			case info.Mode()&fs.ModeSymlink != 0:
				plan.Skipped = append(plan.Skipped, CopySkip{m, "a symbolic link"})
			case info.IsDir():
				plan.Skipped = append(plan.Skipped, CopySkip{m, "a directory; list the files in it"})
			case !info.Mode().IsRegular():
				plan.Skipped = append(plan.Skipped, CopySkip{m, "not a regular file"})
			case info.Size() > MaxCopySize:
				plan.Skipped = append(plan.Skipped, CopySkip{m, fmt.Sprintf("larger than %d MB", MaxCopySize>>20)})
			default:
				found = append(found, CopyFile{Path: m, Size: info.Size(), Mode: info.Mode().Perm()})
			}
		}
	}
	paths := make([]string, len(found))
	for i, f := range found {
		paths[i] = f.Path
	}
	tracked, err := git.Tracked(ctx, repo, paths)
	if err != nil {
		return plan, err
	}
	for _, f := range found {
		if tracked[f.Path] {
			plan.Skipped = append(plan.Skipped, CopySkip{f.Path, "tracked by git, so the worktree has it"})
		} else {
			plan.Files = append(plan.Files, f)
		}
	}
	slices.SortFunc(plan.Files, func(a, b CopyFile) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(plan.Skipped, func(a, b CopySkip) int { return strings.Compare(a.Path, b.Path) })
	return plan, nil
}

// ApplyCopy copies the planned files from repo into worktree, with their
// permission bits. A file the worktree has already is kept, unless force;
// even then, anything there but a regular file is kept. Neither side's
// links are followed out of its directory.
func ApplyCopy(repo, worktree string, files []CopyFile, force bool) (CopyResult, error) {
	result := CopyResult{Copied: []string{}, Existing: []string{}}
	src, err := os.OpenRoot(repo)
	if err != nil {
		return result, err
	}
	defer src.Close()
	dst, err := os.OpenRoot(worktree)
	if err != nil {
		return result, err
	}
	defer dst.Close()
	for _, f := range files {
		name := filepath.FromSlash(f.Path)
		if info, err := dst.Lstat(name); err == nil && (!force || !info.Mode().IsRegular()) {
			result.Existing = append(result.Existing, f.Path)
			continue
		}
		err := copyFile(src, dst, name, f.Mode.Perm(), force)
		if errors.Is(err, fs.ErrExist) && !force { // created since the check
			result.Existing = append(result.Existing, f.Path)
			continue
		}
		if err != nil {
			return result, fmt.Errorf("copy %s: %w", f.Path, err)
		}
		result.Copied = append(result.Copied, f.Path)
	}
	return result, nil
}

func copyFile(src, dst *os.Root, name string, perm fs.FileMode, force bool) error {
	in, err := src.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	if info, err := in.Stat(); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New("no longer a regular file") // replaced since the plan
	}
	if dir := path.Dir(filepath.ToSlash(name)); dir != "." {
		if err := dst.MkdirAll(filepath.FromSlash(dir), 0o755); err != nil {
			return err
		}
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	out, err := dst.OpenFile(name, flags, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(in, MaxCopySize))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = dst.Chmod(name, perm) // the umask applied at creation
	}
	return err
}

// Summary describes the result in a line, such as "copied 2 files (.env,
// .env.local) into the worktree; the agent can read them".
func (r CopyResult) Summary() string {
	var parts []string
	if n := len(r.Copied); n > 0 {
		parts = append(parts, fmt.Sprintf("copied %s (%s) into the worktree; the agent can read them", files(n), strings.Join(r.Copied, ", ")))
	}
	if n := len(r.Existing); n > 0 {
		parts = append(parts, fmt.Sprintf("kept %s the worktree has already (%s)", files(n), strings.Join(r.Existing, ", ")))
	}
	if len(parts) == 0 {
		return "copied no files: none of the listed files exist"
	}
	return strings.Join(parts, "; ")
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}
