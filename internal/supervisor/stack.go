package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/ipc"
)

type stackSetParams struct {
	Task   int64 `json:"task"`
	Parent int64 `json:"parent"` // 0 unstacks the task
}

type retargetParams struct {
	Task    int64 `json:"task"`
	Confirm bool  `json:"confirm"` // without it, only preview
}

// StackView is the stack a task belongs to, from its root task up, parents
// before their children.
type StackView struct {
	Task    int64        `json:"task"`
	Entries []StackEntry `json:"entries"`
	Base    string       `json:"base,omitempty"` // set by an unstack that changed the branch the task updates from
}

// StackEntry is one task in a stack. Behind counts the commits on its
// parent's branch that its branch lacks: a restack would merge them.
type StackEntry struct {
	Task   int64  `json:"task"`
	Title  string `json:"title"`
	Parent int64  `json:"parent,omitempty"`
	Depth  int    `json:"depth"`
	Branch string `json:"branch,omitempty"` // "" until the task starts
	Behind int    `json:"behind"`
}

// RestackResult is a restack: the tasks updated, in order, and the first
// one that could not be, after which nothing else was touched.
type RestackResult struct {
	Task    int64          `json:"task"`
	Updated []UpdateResult `json:"updated"`
	Skipped []int64        `json:"skipped"` // not started: no branch to update
	Stopped *RestackStop   `json:"stopped,omitempty"`
}

// RestackStop is where a restack stopped and why.
type RestackStop struct {
	Task   int64  `json:"task"`
	Reason string `json:"reason"`
}

// RetargetPlan moves a stacked task off a parent whose pull request merged:
// its pull request's base becomes the parent's base, and so does the branch
// it is updated from.
type RetargetPlan struct {
	Task         int64  `json:"task"`
	Parent       int64  `json:"parent"`
	ParentPR     int    `json:"parent_pr"`
	PR           int    `json:"pr,omitempty"` // 0 if the task has no pull request
	PRBase       string `json:"pr_base,omitempty"`
	NewBase      string `json:"new_base"`
	NewParent    int64  `json:"new_parent,omitempty"` // the parent's parent, if the new base is its branch
	Retargeted   bool   `json:"retargeted"`
	EditedPRBase bool   `json:"edited_pr_base"`
}

func (s *supervisor) stackHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"stack.set":      with(s.setStack),
		"stack.show":     with(func(p taskParams) (any, error) { return s.showStack(p.Task) }),
		"stack.restack":  with(s.restack),
		"stack.retarget": with(s.retarget),
	}
}

// taskBranch is the branch of the task's latest worktree, kept after the
// worktree is removed.
func (s *supervisor) taskBranch(task int64) (string, bool, error) {
	w, ok, err := s.store.LatestWorkspace(task)
	if err != nil || !ok || w.State == "creating" || w.State == "failed" {
		return "", false, err
	}
	return w.Branch, true, nil
}

// stackBase is the branch a stacked task starts from and is updated from:
// its parent's. ok is false if the task is not stacked.
func (s *supervisor) stackBase(task int64) (string, bool, error) {
	parent, ok, err := s.store.StackParent(task)
	if err != nil || !ok {
		return "", false, err
	}
	branch, ok, err := s.taskBranch(parent)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, ipc.Errorf("conflict", "task %d is stacked on task %d, which has not started; start it first", task, parent)
	}
	return branch, true, nil
}

func (s *supervisor) setStack(p stackSetParams) (any, error) {
	task, err := s.store.Task(p.Task)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	if p.Parent != 0 {
		parent, err := s.store.Task(p.Parent)
		if err != nil {
			return nil, fmt.Errorf("task %d: %w", p.Parent, err)
		}
		if parent.ProjectID != task.ProjectID {
			return nil, badRequest("task %d is in %s and task %d in %s; a stack stays in one repository", task.ID, task.ProjectName, parent.ID, parent.ProjectName)
		}
		for id := p.Parent; ; {
			if id == task.ID {
				return nil, ipc.Errorf("conflict", "stacking task %d on task %d would make a cycle", task.ID, p.Parent)
			}
			next, ok, err := s.store.StackParent(id)
			if err != nil {
				return nil, err
			}
			if !ok {
				break
			}
			id = next
		}
	}
	var newBase string
	if p.Parent == 0 {
		base, reset, err := s.unstackBase(task.ID)
		if err != nil {
			return nil, err
		}
		if reset { // before unstacking: while stacked, the parent's branch wins anyway
			if err := s.store.ReplaceTaskBase(task.ID, base); err != nil {
				return nil, err
			}
			newBase = base
		}
	}
	if err := s.store.SetStackParent(task.ID, p.Parent); err != nil {
		return nil, err
	}
	view, err := s.showStack(task.ID)
	view.Base = newBase
	return view, err
}

// unstackBase is the branch a stacked task updates from once unstacked. A
// task that started from its parent recorded the parent's branch as its
// base; it takes instead the base of the first ancestor that is not
// stacked. reset is false if the recorded base stays.
func (s *supervisor) unstackBase(task int64) (base string, reset bool, err error) {
	parent, ok, err := s.store.StackParent(task)
	if err != nil || !ok {
		return "", false, err
	}
	branch, started, err := s.taskBranch(parent)
	if err != nil || !started {
		return "", false, err
	}
	if src, _, err := s.store.TaskSource(task); err != nil || src.BaseRef != branch {
		return "", false, err
	}
	root := parent
	for {
		next, ok, err := s.store.StackParent(root)
		if err != nil {
			return "", false, err
		}
		if !ok {
			break
		}
		root = next
	}
	src, _, err := s.store.TaskSource(root)
	return src.BaseRef, err == nil, err
}

func (s *supervisor) showStack(taskID int64) (StackView, error) {
	task, err := s.store.Task(taskID)
	if err != nil {
		return StackView{}, fmt.Errorf("task %d: %w", taskID, err)
	}
	root := taskID
	for {
		parent, ok, err := s.store.StackParent(root)
		if err != nil {
			return StackView{}, err
		}
		if !ok {
			break
		}
		root = parent
	}
	view := StackView{Task: taskID, Entries: []StackEntry{}}
	var walk func(id, parent int64, depth int, parentBranch string) error
	walk = func(id, parent int64, depth int, parentBranch string) error {
		t, err := s.store.Task(id)
		if err != nil {
			return err
		}
		e := StackEntry{Task: id, Title: t.Title, Parent: parent, Depth: depth}
		branch, ok, err := s.taskBranch(id)
		if err != nil {
			return err
		}
		if ok {
			e.Branch = branch
			if parentBranch != "" {
				// Missing branches count as nothing to merge.
				e.Behind, _ = git.Count(s.ops, task.ProjectRoot, "refs/heads/"+branch+"..refs/heads/"+parentBranch)
			}
		}
		view.Entries = append(view.Entries, e)
		children, err := s.store.StackChildren(id)
		if err != nil {
			return err
		}
		for _, c := range children {
			if err := walk(c, id, depth+1, e.Branch); err != nil {
				return err
			}
		}
		return nil
	}
	return view, walk(root, 0, 0, "")
}

// restack merges each stacked task's parent branch into it: the task itself
// if it is stacked, then every task stacked above it, parents first. It
// stops at the first that cannot be updated (a conflict, uncommitted
// changes, a running turn), leaving it and the tasks after it untouched.
func (s *supervisor) restack(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	var order []int64
	if _, ok, err := s.store.StackParent(p.Task); err != nil {
		return nil, err
	} else if ok {
		order = append(order, p.Task)
	}
	var above func(int64) error
	above = func(id int64) error {
		children, err := s.store.StackChildren(id)
		for _, c := range children {
			order = append(order, c)
			if err := above(c); err != nil {
				return err
			}
		}
		return err
	}
	if err := above(p.Task); err != nil {
		return nil, err
	}
	if len(order) == 0 {
		return nil, badRequest("task %d is not stacked and nothing is stacked on it; stack it with `narby task stack %d --on <parent>`", p.Task, p.Task)
	}
	r := RestackResult{Task: p.Task, Updated: []UpdateResult{}, Skipped: []int64{}}
	for _, id := range order {
		if _, started, err := s.taskBranch(id); err != nil {
			return nil, err
		} else if !started {
			r.Skipped = append(r.Skipped, id)
			continue
		}
		base, _, err := s.stackBase(id)
		if err == nil {
			var u any
			if u, err = s.updateTask(updateParams{Task: id, Base: base}); err == nil {
				r.Updated = append(r.Updated, u.(UpdateResult))
				continue
			}
		}
		var ipcErr *ipc.Error
		if !errors.As(translate(err), &ipcErr) {
			return nil, err
		}
		r.Stopped = &RestackStop{Task: id, Reason: ipcErr.Message}
		break
	}
	return r, nil
}

// retarget moves a task off a parent whose pull request GitHub merged: it
// changes the task's pull request base to the parent's base with gh pr edit
// and records that base locally. It changes nothing while the parent's
// pull request is unmerged, and rewrites no history.
func (s *supervisor) retarget(p retargetParams) (any, error) {
	task, err := s.store.Task(p.Task)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	parent, ok, err := s.store.StackParent(task.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, badRequest("task %d is not stacked on another task", task.ID)
	}
	parentBranch, ok, err := s.taskBranch(parent)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ipc.Errorf("conflict", "task %d's parent, task %d, has not started", task.ID, parent)
	}
	repo, err := s.githubReady(task.ProjectRoot)
	if err != nil {
		return nil, err
	}
	parentPR, found, err := s.gh().PullRequestForBranch(s.ops, repo, parentBranch)
	if err != nil {
		return nil, githubError(err)
	}
	if !found || parentPR.IsCrossRepository { // a fork's same-named branch is not the parent
		return nil, ipc.Errorf("conflict", "task %d's parent branch %s has no pull request on %s", task.ID, parentBranch, repo)
	}
	if parentPR.State != "MERGED" {
		return nil, ipc.Errorf("conflict", "the parent's pull request #%d is %s; retarget only after it merges", parentPR.Number, parentPR.State)
	}
	if !git.ValidBranchName(s.ops, task.ProjectRoot, parentPR.BaseRefName) {
		return nil, ipc.Errorf("github", "pull request #%d has an invalid base branch %q", parentPR.Number, parentPR.BaseRefName)
	}
	plan := RetargetPlan{Task: task.ID, Parent: parent, ParentPR: parentPR.Number, NewBase: parentPR.BaseRefName}
	if grand, ok, err := s.store.StackParent(parent); err != nil {
		return nil, err
	} else if ok {
		if b, started, err := s.taskBranch(grand); err != nil {
			return nil, err
		} else if started && b == plan.NewBase {
			plan.NewParent = grand
		}
	}
	branch, started, err := s.taskBranch(task.ID)
	if err != nil {
		return nil, err
	}
	var pr int
	if started {
		own, found, err := s.gh().PullRequestForBranch(s.ops, repo, branch)
		if err != nil {
			return nil, githubError(err)
		}
		if found && !own.IsCrossRepository && own.State == "OPEN" {
			pr, plan.PR, plan.PRBase = own.Number, own.Number, own.BaseRefName
		}
	}
	if !p.Confirm {
		return plan, nil
	}
	defer s.track()()
	if pr != 0 && plan.PRBase != plan.NewBase {
		if err := s.gh().EditBase(s.ops, repo, pr, plan.NewBase); err != nil {
			return nil, githubError(err)
		}
		plan.EditedPRBase = true
	}
	if plan.NewParent == 0 {
		if err := git.Fetch(s.ops, task.ProjectRoot, "origin", "+refs/heads/"+plan.NewBase+":refs/remotes/origin/"+plan.NewBase); err != nil {
			return nil, err
		}
		if err := s.store.ReplaceTaskBase(task.ID, "origin/"+plan.NewBase); err != nil {
			return nil, err
		}
	}
	if err := s.store.SetStackParent(task.ID, plan.NewParent); err != nil {
		return nil, err
	}
	plan.Retargeted = true
	return plan, nil
}
