package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NarForDev/narby/internal/git"
)

// MaxCopySize bounds one file copied into a worktree.
const MaxCopySize = 64 << 20

// maxCopyFiles bounds the files the patterns may find.
const maxCopyFiles = 1000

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
// it is, unless forced. A file that could not be copied is in Failed, and the
// others are still copied.
type CopyResult struct {
	Copied   []string   `json:"copied"`
	Existing []string   `json:"existing"`
	Failed   []CopySkip `json:"failed"`
}

// PlanCopy finds the files patterns (checked by config) name in the
// repository's checkout at repo. Only regular files that git does not track
// are copied: a tracked file is in the worktree already, and links,
// directories and files in .git are skipped. Paths are spelled as on disk.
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
	dirs := map[string][]fs.DirEntry{}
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
			typed := m
			if m = diskName(root.FS(), dirs, m); seen[m] {
				continue
			}
			seen[m] = true
			if git.GitPath(typed) || git.GitPath(m) {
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
				if len(found) == maxCopyFiles {
					return plan, fmt.Errorf("copy: the patterns find more than %d files; list fewer", maxCopyFiles)
				}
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

// diskName spells the slash-separated path p as its directories do. On a
// case-insensitive file system fs.Glob returns a plain path as typed
// ("readme.md" for README.md), and git's index knows only the real name.
// dirs caches directory listings.
func diskName(fsys fs.FS, dirs map[string][]fs.DirEntry, p string) string {
	steps := strings.Split(p, "/")
	dir := "."
	for i, step := range steps {
		entries, ok := dirs[dir]
		if !ok {
			entries, _ = fs.ReadDir(fsys, dir) // unreadable: keep the name; Lstat decides
			dirs[dir] = entries
		}
		if !slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == step }) {
			if j := slices.IndexFunc(entries, func(e fs.DirEntry) bool { return strings.EqualFold(e.Name(), step) }); j >= 0 {
				steps[i] = entries[j].Name()
			}
		}
		dir = path.Join(dir, steps[i])
	}
	return strings.Join(steps, "/")
}

// ApplyCopy copies the planned files from repo into worktree, with their
// permission bits. A file the worktree has already is kept, unless force;
// even then, anything there but a regular file is kept. Neither side's
// links are followed out of its directory. A file that cannot be copied is
// reported in the result and the error, and the rest are still copied.
func ApplyCopy(repo, worktree string, copies []CopyFile, force bool) (CopyResult, error) {
	result := CopyResult{Copied: []string{}, Existing: []string{}, Failed: []CopySkip{}}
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
	for _, f := range copies {
		name := filepath.FromSlash(f.Path)
		old, err := dst.Lstat(name)
		if err == nil && (!force || !old.Mode().IsRegular()) {
			result.Existing = append(result.Existing, f.Path)
			continue
		}
		if err != nil {
			old = nil
		}
		err = copyFile(src, dst, name, f.Mode.Perm(), old)
		if errors.Is(err, fs.ErrExist) && old == nil { // created since the check
			result.Existing = append(result.Existing, f.Path)
			continue
		}
		if err != nil {
			result.Failed = append(result.Failed, CopySkip{f.Path, err.Error()})
			continue
		}
		result.Copied = append(result.Copied, f.Path)
	}
	if n := len(result.Failed); n > 0 {
		reasons := make([]string, n)
		for i, f := range result.Failed {
			reasons[i] = f.Path + " (" + f.Reason + ")"
		}
		return result, fmt.Errorf("could not copy %s: %s", files(n), strings.Join(reasons, ", "))
	}
	return result, nil
}

// copyFile copies name from src to dst. A new file is created exclusively.
// An existing one, old, is replaced by renaming a complete copy over it, so
// a failed read leaves it as it was and a hard link to it is not written
// through; a read-only one is made writable first, as Windows requires.
func copyFile(src, dst *os.Root, name string, perm fs.FileMode, old fs.FileInfo) error {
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
			return fmt.Errorf("cannot make its directory: %v", err) // not fs.ErrExist: a file is in the way
		}
	}
	target := name
	if old != nil {
		target = name + ".narby-" + rand.Text()[:8] + ".tmp"
	}
	out, err := dst.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(in, MaxCopySize+1))
	if err == nil && n > MaxCopySize {
		err = fmt.Errorf("larger than %d MB", MaxCopySize>>20) // grew since the plan
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && old != nil {
		if old.Mode().Perm()&0o200 == 0 {
			err = dst.Chmod(name, 0o600)
		}
		if err == nil {
			err = dst.Rename(target, name)
		}
	}
	if err == nil {
		return dst.Chmod(name, perm) // after writing, as perm may be read-only
	}
	_ = dst.Remove(target) // our own new file, never the one it would replace
	return err
}

// withoutCopies leaves out of ignored, paths in worktree as git status
// reports them, the files the patterns copy from repo that are still
// byte-identical to the checkout's: removing those loses nothing. If the
// patterns cannot be read, ignored is returned as it is.
func withoutCopies(ctx context.Context, repo, worktree string, patterns, ignored []string) []string {
	if len(patterns) == 0 || len(ignored) == 0 {
		return ignored
	}
	plan, err := PlanCopy(ctx, repo, patterns)
	if err != nil {
		return ignored
	}
	src, err := os.OpenRoot(repo)
	if err != nil {
		return ignored
	}
	defer src.Close()
	dst, err := os.OpenRoot(worktree)
	if err != nil {
		return ignored
	}
	defer dst.Close()
	unchanged := func(p string) bool {
		return slices.ContainsFunc(plan.Files, func(f CopyFile) bool { return f.Path == p }) && sameContent(src, dst, filepath.FromSlash(p))
	}
	var kept []string
	for _, p := range ignored {
		keep := false
		if dir, ok := strings.CutSuffix(p, "/"); ok { // wholly ignored: every file in it must be a copy
			err := fs.WalkDir(dst.FS(), dir, func(name string, d fs.DirEntry, err error) error {
				if err != nil || !d.IsDir() && !unchanged(name) {
					keep = true
					return fs.SkipAll
				}
				return nil
			})
			keep = keep || err != nil
		} else {
			keep = !unchanged(p)
		}
		if keep {
			kept = append(kept, p)
		}
	}
	return kept
}

// sameContent reports whether name is a regular file in b with a's content.
func sameContent(a, b *os.Root, name string) bool {
	info, err := b.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxCopySize {
		return false
	}
	x, err1 := a.ReadFile(name)
	y, err2 := b.ReadFile(name)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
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
	if n := len(r.Failed); n > 0 {
		failed := make([]string, n)
		for i, f := range r.Failed {
			failed[i] = f.Path
		}
		parts = append(parts, fmt.Sprintf("could not copy %s (%s)", files(n), strings.Join(failed, ", ")))
	}
	if len(parts) == 0 {
		return "copied no files: the list finds no untracked files to copy in the repository's checkout"
	}
	return strings.Join(parts, "; ")
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}
