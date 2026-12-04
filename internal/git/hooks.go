package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ErrHooksChanged means git would run hooks from inside a linked worktree
// that differ from the same files in the repository's main checkout.
var ErrHooksChanged = errors.New("git hooks inside the worktree differ from the repository's checkout")

// checkHooks refuses, before a command that runs hooks (commit, merge,
// push), when dir is a linked worktree whose hooks directory is inside it,
// as with a relative core.hooksPath (.husky/_, .githooks): whoever can write
// the worktree, such as an agent, could have written them, and hooks run
// with the user's privileges. Hooks byte-identical to the main checkout's
// still run. The default .git/hooks is outside linked worktrees.
func checkHooks(ctx context.Context, dir string) error {
	out, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-path", "hooks")
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		return fmt.Errorf("git rev-parse: unexpected output %q", out)
	}
	top, hooks := filepath.FromSlash(lines[0]), filepath.FromSlash(lines[1])
	rel, err := filepath.Rel(top, hooks) // case-insensitive on Windows
	if err != nil || rel != "." && !filepath.IsLocal(rel) {
		return nil
	}
	list, err := Worktrees(ctx, dir)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errors.New("git lists no main worktree")
	}
	if r, err := filepath.Rel(list[0].Path, top); err == nil && r == "." {
		return nil // the main checkout's own hooks
	}
	rel = filepath.ToSlash(rel)
	changed := changedHooks(top, list[0].Path, rel)
	if path.Base(rel) == "_" && path.Dir(rel) != "." {
		// husky's .husky/_ hooks run the scripts beside it, in .husky.
		changed = append(changed, changedHooks(top, list[0].Path, path.Dir(rel))...)
	}
	if len(changed) == 0 {
		return nil
	}
	if len(changed) > 5 {
		changed = append(changed[:5], fmt.Sprintf("and %d more", len(changed)-5))
	}
	return fmt.Errorf("%w: %s", ErrHooksChanged, strings.Join(changed, ", "))
}

// changedHooks lists the files directly in dir (git runs only those) in the
// worktree whose content is not the same file's in the main checkout. A hooks
// directory that cannot be read inside the worktree, such as a link out of
// it, counts as changed.
func changedHooks(worktree, main, dir string) []string {
	wt, err := os.OpenRoot(worktree)
	if err != nil {
		return []string{dir}
	}
	defer wt.Close()
	entries, err := fs.ReadDir(wt.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // no hooks to run
	}
	if err != nil {
		return []string{dir}
	}
	checkout, err := os.OpenRoot(main)
	if err != nil {
		return []string{dir}
	}
	defer checkout.Close()
	var changed []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := path.Join(dir, e.Name())
		a, errA := readHook(wt, name)
		b, errB := readHook(checkout, name)
		if errA != nil || errB != nil || !bytes.Equal(a, b) {
			changed = append(changed, name)
		}
	}
	return changed
}

func readHook(root *os.Root, name string) ([]byte, error) {
	f, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxStdout+1))
	if err == nil && len(data) > maxStdout {
		err = errors.New(name + " is too large to compare")
	}
	return data, err
}

// CheckoutHooksPath returns core.hooksPath if it is relative: git then runs
// hooks from the working tree they run in, so a new worktree's post-checkout
// hook comes from the branch being checked out. It is "" otherwise.
func CheckoutHooksPath(ctx context.Context, repo string) (string, error) {
	out, err := Run(ctx, repo, DefaultTimeout, "config", "--get", "--type=path", "core.hooksPath")
	if exitCode(err) == 1 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	if p == "" || strings.HasPrefix(p, "/") || filepath.IsAbs(filepath.FromSlash(p)) {
		return "", nil
	}
	return p, nil
}

// addWorktree runs a git worktree add in repo. With a relative
// core.hooksPath, hooks are disabled for it, by pointing core.hooksPath at
// an empty directory, so nothing from the checked-out branch runs.
func addWorktree(ctx context.Context, repo string, args ...string) error {
	hooks, err := CheckoutHooksPath(ctx, repo)
	if err != nil {
		return err
	}
	if hooks != "" {
		empty, err := os.MkdirTemp("", "narby-no-hooks-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(empty)
		args = append([]string{"-c", "core.hooksPath=" + empty}, args...)
	}
	_, err = Run(ctx, repo, WorktreeTimeout, args...)
	return err
}
