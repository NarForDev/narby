package git

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// WorktreeTimeout bounds a checkout, which can be slow on large repositories.
const WorktreeTimeout = 10 * time.Minute

var (
	ErrBare     = errors.New("bare repositories have no working tree")
	ErrNoCommit = errors.New("no commit named")
)

// TopLevel returns the root of the working tree containing dir.
func TopLevel(ctx context.Context, dir string) (string, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--is-bare-repository", "--show-toplevel")
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if lines[0] == "true" || len(lines) < 2 {
		return "", ErrBare
	}
	return filepath.FromSlash(lines[1]), nil
}

// ResolveCommit returns the full commit ID that ref names.
func ResolveCommit(ctx context.Context, dir, ref string) (string, error) {
	// --end-of-options stops a ref like "--upload-pack=x" being read as an option.
	out, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if exitCode(err) == 1 {
		return "", fmt.Errorf("%w %s", ErrNoCommit, ref)
	}
	return strings.TrimSpace(out), err
}

// BranchCommit returns the commit a local branch points at, if it exists.
func BranchCommit(ctx context.Context, dir, branch string) (string, bool, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if exitCode(err) == 1 {
		return "", false, nil
	}
	return strings.TrimSpace(out), err == nil, err
}

// AddWorktree creates a new branch at base and checks it out at path. Hooks
// the checkout would take from the branch itself do not run (see
// CheckoutHooksPath).
func AddWorktree(ctx context.Context, repo, path, branch, base string) error {
	return addWorktree(ctx, repo, "worktree", "add", "-b", branch, "--", path, base)
}

// RemoveWorktree removes a worktree. Without force, git refuses if it has
// modified or untracked files.
func RemoveWorktree(ctx context.Context, repo, path string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	_, err := Run(ctx, repo, DefaultTimeout, append(args, "--", path)...)
	return err
}

// PruneWorktrees forgets worktrees whose directories no longer exist.
func PruneWorktrees(ctx context.Context, repo string) error {
	_, err := Run(ctx, repo, DefaultTimeout, "worktree", "prune")
	return err
}

// CheckoutWorktree checks out an existing branch at path, with hooks as for
// AddWorktree.
func CheckoutWorktree(ctx context.Context, repo, path, branch string) error {
	return addWorktree(ctx, repo, "worktree", "add", "--", path, branch)
}

// Dirty reports whether dir has modified, staged, or untracked files.
func Dirty(ctx context.Context, dir string) (bool, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "status", "--porcelain")
	return strings.TrimSpace(out) != "", err
}

// Ignored lists files and directories in dir that .gitignore excludes
// (directories that are wholly ignored appear once, with a trailing slash).
func Ignored(ctx context.Context, dir string) ([]string, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "status", "--porcelain", "--ignored")
	if err != nil {
		return nil, err
	}
	var ignored []string
	for _, line := range strings.Split(out, "\n") {
		if path, ok := strings.CutPrefix(line, "!! "); ok {
			ignored = append(ignored, path)
		}
	}
	return ignored, nil
}

type Worktree struct {
	Path   string
	Head   string
	Branch string // short name; empty when detached
}

// Worktrees lists the repository's worktrees, including the main one.
func Worktrees(ctx context.Context, repo string) ([]Worktree, error) {
	out, err := Run(ctx, repo, DefaultTimeout, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []Worktree
	for _, block := range strings.Split(strings.TrimSpace(out), "\n\n") {
		var w Worktree
		for _, line := range strings.Split(block, "\n") {
			key, value, _ := strings.Cut(line, " ")
			switch key {
			case "worktree":
				w.Path = filepath.FromSlash(value)
			case "HEAD":
				w.Head = value
			case "branch":
				w.Branch = strings.TrimPrefix(value, "refs/heads/")
			}
		}
		if w.Path != "" {
			list = append(list, w)
		}
	}
	return list, nil
}

// maxPathspecBytes bounds the paths one command line carries: Windows
// allows 32 KiB in all, and ls-files cannot read pathspecs from stdin.
const maxPathspecBytes = 16 << 10

// Tracked returns which of paths, relative to dir and slash-separated, git
// tracks in dir's index. Many paths take several git commands.
func Tracked(ctx context.Context, dir string, paths []string) (map[string]bool, error) {
	tracked := map[string]bool{}
	for len(paths) > 0 {
		args := []string{"ls-files", "-z", "--"}
		for size := 0; len(paths) > 0 && (size == 0 || size+len(paths[0]) < maxPathspecBytes); paths = paths[1:] {
			args = append(args, ":(literal)"+paths[0]) // no pathspec magic in the name
			size += len(args[len(args)-1]) + 1
		}
		out, err := Run(ctx, dir, DefaultTimeout, args...)
		if err != nil {
			return nil, err
		}
		for _, p := range strings.Split(out, "\x00") {
			if p != "" {
				tracked[p] = true
			}
		}
	}
	return tracked, nil
}
