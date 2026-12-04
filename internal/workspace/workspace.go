// Package workspace creates and removes task worktrees so that a crash at any
// point leaves a record that Reconcile can finish or undo.
//
// Each change records its intent in the store before touching disk. Narby only
// deletes what it created and nobody could have used yet: a workspace that
// reached "ready" is never removed automatically, a dirty worktree is never
// removed, and branches are never deleted: starting a task again resumes its
// branch.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/store"
)

var (
	// ErrConflict means existing state prevents the change; nothing was modified.
	ErrConflict = errors.New("conflict")
	// ErrDirty means the worktree has uncommitted or untracked files.
	ErrDirty = errors.New("workspace has uncommitted or untracked files")
	// ErrIgnored means removal would delete gitignored files.
	ErrIgnored = errors.New("workspace has gitignored files that removal would delete")
)

type Manager struct {
	store *store.Store
	root  string
	mu    sync.Mutex
	locks map[int64]*sync.Mutex
}

// New manages worktrees under root, one directory per project and task.
// root is created and resolved to its real absolute path, the form git
// records for worktrees, so the two can be compared.
func New(st *store.Store, root string) (*Manager, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	return &Manager{store: st, root: real, locks: map[int64]*sync.Mutex{}}, nil
}

// Root is the directory holding every Narby worktree.
func (m *Manager) Root() string { return m.root }

// lock serializes git operations within one repository; different
// repositories proceed in parallel.
func (m *Manager) lock(projectID int64) func() {
	m.mu.Lock()
	l, ok := m.locks[projectID]
	if !ok {
		l = &sync.Mutex{}
		m.locks[projectID] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func branchName(task store.Task) string {
	return "narby/" + strconv.FormatInt(task.ID, 10) + "-" + task.Slug
}

// Create checks out the task's branch in its own worktree. A new branch
// starts at baseRef. If an earlier workspace of this task left its branch
// behind, that branch is resumed as is and baseRef is ignored.
func (m *Manager) Create(ctx context.Context, task store.Task, baseRef string) (store.Workspace, error) {
	defer m.lock(task.ProjectID)()
	repo := task.ProjectRoot
	w := store.Workspace{
		TaskID: task.ID,
		Path:   filepath.Join(m.root, strconv.FormatInt(task.ProjectID, 10), strconv.FormatInt(task.ID, 10)),
		Branch: branchName(task),
		State:  "creating",
	}
	head, resume, err := git.BranchCommit(ctx, repo, w.Branch)
	if err != nil {
		return store.Workspace{}, err
	}
	if resume {
		if used, err := m.store.TaskUsedBranch(task.ID, w.Branch); err != nil {
			return store.Workspace{}, err
		} else if !used {
			return store.Workspace{}, fmt.Errorf("%w: branch %s already exists and was not created for this task", ErrConflict, w.Branch)
		}
		w.BaseCommit = head
	} else if w.BaseCommit, err = git.ResolveCommit(ctx, repo, baseRef); err != nil {
		return store.Workspace{}, err
	}
	if exists, err := PathExists(w.Path); err != nil {
		return store.Workspace{}, err
	} else if exists {
		return store.Workspace{}, fmt.Errorf("%w: %s already exists", ErrConflict, w.Path)
	}
	if err := os.MkdirAll(filepath.Dir(w.Path), 0o700); err != nil {
		return store.Workspace{}, err
	}

	w.ID, err = m.store.InsertWorkspace(task.ID, w.Path, w.Branch, w.BaseCommit, time.Now()) // intent first
	if errors.Is(err, store.ErrConflict) {
		return store.Workspace{}, fmt.Errorf("%w: task %d already has a workspace", ErrConflict, task.ID)
	}
	if err != nil {
		return store.Workspace{}, err
	}
	if resume {
		err = git.CheckoutWorktree(ctx, repo, w.Path, w.Branch)
	} else {
		err = git.AddWorktree(ctx, repo, w.Path, w.Branch, w.BaseCommit)
	}
	if err == nil {
		err = m.verify(ctx, repo, w)
	}
	if err != nil {
		if ctx.Err() != nil {
			return w, err // shutting down: the next start's Reconcile finishes or undoes it
		}
		m.undo(repo, w)
		if setErr := m.store.SetWorkspaceState(w.ID, "creating", "failed", err.Error(), time.Now()); setErr != nil {
			log.Printf("record failed workspace %d: %v", w.ID, setErr)
		}
		w.State = "failed"
		return w, err
	}
	if err := m.store.WorkspaceReady(w, time.Now()); err != nil {
		return w, err
	}
	w.State = "ready"
	return w, nil
}

// CheckRemovable returns the error Remove would refuse with now, so that a
// caller can refuse before doing anything else, such as a cleanup script.
func (m *Manager) CheckRemovable(ctx context.Context, task store.Task, discardIgnored bool, copyPatterns []string) error {
	defer m.lock(task.ProjectID)()
	_, err := m.removable(ctx, task, discardIgnored, copyPatterns)
	return err
}

// removable returns the task's workspace if Remove may delete it. The caller
// holds the project's lock.
func (m *Manager) removable(ctx context.Context, task store.Task, discardIgnored bool, copyPatterns []string) (store.Workspace, error) {
	w, ok, err := m.store.LatestWorkspace(task.ID)
	if err != nil {
		return w, err
	}
	if !ok || w.State != "ready" {
		return w, fmt.Errorf("%w: task %d has no ready workspace", ErrConflict, task.ID)
	}
	if exists, err := PathExists(w.Path); err != nil || !exists {
		return w, err
	}
	if dirty, err := git.Dirty(ctx, w.Path); err != nil {
		return w, err
	} else if dirty {
		return w, fmt.Errorf("%w: %s", ErrDirty, w.Path)
	}
	if !discardIgnored {
		if ignored, err := git.Ignored(ctx, w.Path); err != nil {
			return w, err
		} else if ignored = withoutCopies(ctx, task.ProjectRoot, w.Path, copyPatterns, ignored); len(ignored) > 0 {
			return w, fmt.Errorf("%w: %s", ErrIgnored, summarize(ignored))
		}
	}
	return w, nil
}

// Remove deletes a task's ready worktree. Its branch is always kept. It
// refuses if the worktree has uncommitted or untracked files, and if it has
// gitignored files unless discardIgnored is set. Ignored files copyPatterns
// copy from the repository's checkout and that are unchanged do not count:
// the checkout still has them.
func (m *Manager) Remove(ctx context.Context, task store.Task, discardIgnored bool, copyPatterns []string) error {
	defer m.lock(task.ProjectID)()
	w, err := m.removable(ctx, task, discardIgnored, copyPatterns)
	if err != nil {
		return err
	}
	if err := m.store.SetWorkspaceState(w.ID, "ready", "removing", "", time.Now()); err != nil {
		return err
	}
	if err := m.removeFromDisk(ctx, task.ProjectRoot, w); err != nil {
		if ctx.Err() == nil {
			_ = m.store.SetWorkspaceState(w.ID, "removing", "ready", "", time.Now())
		}
		return err
	}
	return m.store.WorkspaceRemoved(w, time.Now())
}

// Reconcile finishes or undoes creates and removes interrupted by a crash or
// shutdown. Running it again has no further effect.
func (m *Manager) Reconcile(ctx context.Context) error {
	pending, err := m.store.PendingWorkspaces()
	if err != nil {
		return err
	}
	var errs []error
	for _, w := range pending {
		if err := m.reconcile(ctx, w); err != nil {
			errs = append(errs, fmt.Errorf("workspace %d: %w", w.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) reconcile(ctx context.Context, w store.Workspace) error {
	task, err := m.store.Task(w.TaskID)
	if err != nil {
		return err
	}
	if exists, err := PathExists(task.ProjectRoot); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("repository %s is unavailable; will retry next start", task.ProjectRoot)
	}
	defer m.lock(task.ProjectID)()
	now := time.Now()
	switch w.State {
	case "creating":
		wt, found, err := lookup(ctx, task.ProjectRoot, w.Path)
		if err != nil {
			return err // git could not answer: decide on the next start
		}
		if found && matches(wt, w) {
			return m.store.WorkspaceReady(w, now)
		}
		m.undo(task.ProjectRoot, w)
		return m.store.SetWorkspaceState(w.ID, "creating", "failed", "interrupted before it was ready", now)
	case "removing":
		if err := m.removeFromDisk(ctx, task.ProjectRoot, w); err != nil {
			if ctx.Err() != nil {
				return err // stopping: it may be half-removed, so retry next start
			}
			// Still on disk (for example, edited since): it is usable again.
			return errors.Join(err, m.store.SetWorkspaceState(w.ID, "removing", "ready", "", now))
		}
		return m.store.WorkspaceRemoved(w, now)
	}
	return nil
}

// verify checks that git registered the worktree on the expected branch and commit.
func (m *Manager) verify(ctx context.Context, repo string, w store.Workspace) error {
	wt, found, err := lookup(ctx, repo, w.Path)
	switch {
	case err != nil:
		return err
	case !found:
		return fmt.Errorf("git does not list worktree %s", w.Path)
	case !matches(wt, w):
		return fmt.Errorf("worktree %s is on %q at %s, expected %q at %s", w.Path, wt.Branch, wt.Head, w.Branch, w.BaseCommit)
	}
	return nil
}

func matches(wt git.Worktree, w store.Workspace) bool {
	return wt.Branch == w.Branch && wt.Head == w.BaseCommit
}

// lookup finds the worktree git has registered at path.
func lookup(ctx context.Context, repo, path string) (git.Worktree, bool, error) {
	list, err := git.Worktrees(ctx, repo)
	if err != nil {
		return git.Worktree{}, false, err
	}
	for _, wt := range list {
		if SamePath(wt.Path, path) {
			return wt, true, nil
		}
	}
	return git.Worktree{}, false, nil
}

// summarize names up to five paths.
func summarize(paths []string) string {
	if len(paths) <= 5 {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:5], ", "), len(paths)-5)
}

// undo removes what a failed or interrupted create made. It runs even while
// the request's context is cancelled, with its own time limit.
func (m *Manager) undo(repo string, w store.Workspace) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*git.DefaultTimeout)
	defer cancel()
	report := func(step string, err error) {
		if err != nil {
			log.Printf("undo workspace %d: %s: %v", w.ID, step, err)
		}
	}
	if _, found, err := lookup(ctx, repo, w.Path); err != nil {
		report("list worktrees", err)
	} else if found {
		report("remove worktree", git.RemoveWorktree(ctx, repo, w.Path, true))
	}
	// Nothing existed at this path before the create began.
	report("remove directory", os.RemoveAll(w.Path))
	report("prune", git.PruneWorktrees(ctx, repo))
	// The branch is kept; starting the task again resumes it.
}

func (m *Manager) removeFromDisk(ctx context.Context, repo string, w store.Workspace) error {
	exists, err := PathExists(w.Path)
	if err != nil {
		return err
	}
	if !exists { // deleted by hand: forget git's record of it
		return git.PruneWorktrees(ctx, repo)
	}
	return git.RemoveWorktree(ctx, repo, w.Path, false) // git refuses if dirty
}

// PathExists reports whether path exists, distinguishing absence from errors
// such as permission denied.
func PathExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// SamePath compares paths as the OS does: case-insensitively on Windows.
func SamePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Within reports whether path is root or inside it.
func Within(path, root string) bool {
	if runtime.GOOS == "windows" {
		path, root = strings.ToLower(path), strings.ToLower(root)
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
