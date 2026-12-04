package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/workspace"
)

// maxCommitMessage bounds a commit message.
const maxCommitMessage = 16 << 10

// maxPushLog bounds the commits a push preview lists.
const maxPushLog = 20

type commitParams struct {
	Task    int64  `json:"task"`
	Message string `json:"message"`
	All     bool   `json:"all"` // stage every change, untracked files included, first
}

type pushParams struct {
	Task   int64  `json:"task"`
	Remote string `json:"remote"` // "origin" if ""
	Force  bool   `json:"force"`  // overwrite the remote branch, with a lease
	DryRun bool   `json:"dry_run"`
	// ExpectHead, if set, is the commit the preview showed; the push is
	// refused if the branch has moved since.
	ExpectHead string `json:"expect_head"`
}

type updateParams struct {
	Task int64  `json:"task"`
	Base string `json:"base"` // the task's recorded base branch if ""
}

// BranchStatus is a task worktree's branch and uncommitted changes.
type BranchStatus struct {
	Task       int64  `json:"task"`
	TaskBranch string `json:"task_branch"`
	git.Status
}

// CommitResult is a commit made in a task's worktree.
type CommitResult struct {
	Task   int64        `json:"task"`
	Branch string       `json:"branch"`
	Commit string       `json:"commit"`
	Files  []git.Change `json:"files"` // what was staged; untracked files have status "?"
	Notice string       `json:"notice,omitempty"`
}

// PushPlan is what a push sends: the commits on Branch that Remote does not
// have, as far as the last fetch knows.
type PushPlan struct {
	Task       int64          `json:"task"`
	Remote     string         `json:"remote"`
	Branch     string         `json:"branch"`
	Head       string         `json:"head"`
	RemoteHead string         `json:"remote_head"` // the remote-tracking commit; "" if the branch is new there
	Ahead      int            `json:"ahead"`       // commits to send
	Behind     int            `json:"behind"`      // remote commits the branch lacks; a push needs --force
	Commits    []git.LogEntry `json:"commits"`     // the newest of those to send, at most 20
	Force      bool           `json:"force"`
	Pushed     bool           `json:"pushed"`
}

// UpdateResult is a task branch brought up to date with its base.
type UpdateResult struct {
	Task       int64  `json:"task"`
	Branch     string `json:"branch"`
	Base       string `json:"base"`
	BaseCommit string `json:"base_commit"`
	Before     string `json:"before"`
	After      string `json:"after"`
	Result     string `json:"result"` // up_to_date, fast_forward or merged
}

func (s *supervisor) branchHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"git.status": with(s.branchStatus),
		"git.commit": with(s.commitTask),
		"git.push":   with(s.pushTask),
		"git.update": with(s.updateTask),
	}
}

func (s *supervisor) branchStatus(p taskParams) (any, error) {
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	st, err := git.WorktreeStatus(s.ops, w.Path)
	return BranchStatus{Task: p.Task, TaskBranch: w.Branch, Status: st}, err
}

// readyToChange returns the worktree's status if it is on the task's branch
// with no merge, rebase or other operation unfinished.
func (s *supervisor) readyToChange(w store.Workspace) (git.Status, error) {
	st, err := git.WorktreeStatus(s.ops, w.Path)
	if err != nil {
		return st, err
	}
	if st.Branch != w.Branch {
		on := "a detached HEAD"
		if st.Branch != "" {
			on = "branch " + st.Branch
		}
		return st, ipc.Errorf("conflict", "task %d's worktree is on %s, not its branch %s; check it out again first", w.TaskID, on, w.Branch)
	}
	if st.Operation != "" || len(st.Conflicted) > 0 {
		return st, ipc.Errorf("conflict", "a %s is unfinished in %s; finish or abort it there first", cmp(st.Operation, "merge"), w.Path)
	}
	return st, nil
}

func cmp(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// commitTask commits in the task's worktree: what is staged, or with All
// every change. It refuses an empty commit.
func (s *supervisor) commitTask(p commitParams) (any, error) {
	message := strings.TrimSpace(p.Message)
	if message == "" || len(message) > maxCommitMessage || strings.ContainsRune(message, 0) {
		return nil, badRequest("a commit message must be 1 to %d bytes, without NUL", maxCommitMessage)
	}
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	if err := s.agents.Hold(p.Task); err != nil {
		return nil, err
	}
	defer s.agents.Release(p.Task)
	defer s.track()()
	st, err := s.readyToChange(w)
	if err != nil {
		return nil, err
	}
	files := slices.Clone(st.Staged)
	if p.All {
		for _, c := range st.Unstaged {
			if !slices.ContainsFunc(files, func(f git.Change) bool { return f.Path == c.Path }) {
				files = append(files, c)
			}
		}
		for _, path := range st.Untracked {
			files = append(files, git.Change{Path: path, Status: "?"})
		}
	}
	if len(files) == 0 {
		if p.All || len(st.Unstaged)+len(st.Untracked) == 0 {
			return nil, ipc.Errorf("conflict", "nothing to commit in task %d's worktree", p.Task)
		}
		return nil, ipc.Errorf("conflict", "nothing is staged in task %d's worktree (%d modified, %d untracked); stage files there or use --all",
			p.Task, len(st.Unstaged), len(st.Untracked))
	}
	commit, err := git.Commit(s.ops, w.Path, message, p.All)
	if err != nil {
		return nil, err
	}
	result := CommitResult{Task: p.Task, Branch: w.Branch, Commit: commit, Files: files}
	if src, _, err := s.store.TaskSource(p.Task); err == nil && src.FromFork {
		result.Notice = forkNotice // commit hooks just ran on it
	}
	return result, nil
}

// pushTask pushes the task's branch to the branch of the same name on a
// remote. A dry run only reports the plan. It never forces unless asked,
// and then only with a lease on the remote-tracking commit it showed.
func (s *supervisor) pushTask(p pushParams) (any, error) {
	if p.Remote == "" {
		p.Remote = "origin"
	}
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	if !p.DryRun {
		if err := s.agents.Hold(p.Task); err != nil {
			return nil, err
		}
		defer s.agents.Release(p.Task)
		defer s.track()()
	}
	plan, err := s.pushPlan(w, p.Remote)
	if err != nil || p.DryRun {
		return plan, err
	}
	plan.Force = p.Force
	switch {
	case p.ExpectHead != "" && p.ExpectHead != plan.Head:
		return nil, ipc.Errorf("conflict", "%s moved to %s since the preview; run the push again", plan.Branch, short(plan.Head))
	// Ahead counts commits on no remote branch, so it is 0 when the branch
	// moved onto commits pushed elsewhere (a restack fast-forward): only the
	// remote branch being at the head means there is nothing to push.
	case plan.RemoteHead != "" && plan.RemoteHead == plan.Head:
		return nil, ipc.Errorf("conflict", "%s on %s is already up to date", plan.Branch, plan.Remote)
	case plan.Behind > 0 && !p.Force:
		return nil, ipc.Errorf("conflict", "%s on %s has %d commit(s) the task branch lacks (as of the last fetch); merge them in the worktree (git merge %s/%s) and push again, or replace them with --force (with a lease)",
			plan.Branch, plan.Remote, plan.Behind, plan.Remote, plan.Branch)
	}
	if err := git.Push(s.ops, w.Path, plan.Remote, plan.Branch, p.Force, plan.RemoteHead); err != nil {
		return nil, err
	}
	plan.Pushed = true
	return plan, nil
}

func (s *supervisor) pushPlan(w store.Workspace, remote string) (PushPlan, error) {
	plan := PushPlan{Task: w.TaskID, Remote: remote, Branch: w.Branch, Commits: []git.LogEntry{}}
	remotes, err := git.Remotes(s.ops, w.Path)
	if err != nil {
		return plan, err
	}
	if !slices.Contains(remotes, remote) {
		return plan, ipc.Errorf("not_found", "the repository has no remote named %q (it has: %s)", remote, cmp(strings.Join(remotes, ", "), "none"))
	}
	head, ok, err := git.BranchCommit(s.ops, w.Path, w.Branch)
	if err != nil {
		return plan, err
	}
	if !ok {
		return plan, ipc.Errorf("conflict", "task %d's branch %s does not exist", w.TaskID, w.Branch)
	}
	plan.Head = head
	local := "refs/heads/" + w.Branch
	tracking := "refs/remotes/" + remote + "/" + w.Branch
	if plan.RemoteHead, _, err = git.RefCommit(s.ops, w.Path, tracking); err != nil {
		return plan, err
	}
	notOnRemote := []string{local, "--not", "--remotes=" + remote}
	if plan.Ahead, err = git.Count(s.ops, w.Path, notOnRemote...); err != nil {
		return plan, err
	}
	if plan.RemoteHead != "" {
		if plan.Behind, err = git.Count(s.ops, w.Path, local+".."+tracking); err != nil {
			return plan, err
		}
	}
	plan.Commits, err = git.Log(s.ops, w.Path, maxPushLog, notOnRemote...)
	return plan, err
}

// updateTask merges the task's base branch into its branch. Merging, not
// rebasing: a task branch may already be pushed or have a pull request, and
// a merge keeps its published commits, so the next push needs no force. A
// merge that conflicts is aborted, leaving the worktree as it was, and the
// conflicting files are reported.
func (s *supervisor) updateTask(p updateParams) (any, error) {
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	base := p.Base
	if base == "" {
		if base, _, err = s.stackBase(p.Task); err != nil { // a stacked task updates from its parent
			return nil, err
		}
	}
	if base == "" {
		src, _, err := s.store.TaskSource(p.Task)
		if err != nil {
			return nil, err
		}
		if base = src.BaseRef; base == "" {
			return nil, badRequest("task %d has no recorded base branch; give one with --base", p.Task)
		}
	}
	if strings.HasPrefix(base, "-") {
		return nil, badRequest("invalid base %q", base)
	}
	baseCommit, err := s.commit(w.Path, base)
	if err != nil {
		return nil, err
	}
	if err := s.agents.Hold(p.Task); err != nil {
		return nil, err
	}
	defer s.agents.Release(p.Task)
	defer s.track()()
	st, err := s.readyToChange(w)
	if err != nil {
		return nil, err
	}
	if !st.Clean() {
		return nil, fmt.Errorf("%w: %s; commit or discard the changes first", workspace.ErrDirty, w.Path)
	}
	r := UpdateResult{Task: p.Task, Branch: w.Branch, Base: base, BaseCommit: baseCommit, Before: st.Head}
	r.After, err = git.Merge(s.ops, w.Path, base)
	var conflict *git.MergeConflictError
	if errors.As(err, &conflict) {
		return nil, ipc.Errorf("conflict", "%v; resolve them with a merge in %s, or ask the agent to", err, w.Path)
	}
	if err != nil {
		return nil, err
	}
	switch r.After {
	case r.Before:
		r.Result = "up_to_date"
	case baseCommit:
		r.Result = "fast_forward"
	default:
		r.Result = "merged"
	}
	return r, nil
}

// recordBase remembers the branch a started task came from, for narby
// update, unless its source already named one. A commit ID or tag names no
// branch, and HEAD names the branch the repository's checkout is on.
func (s *supervisor) recordBase(task store.Task, ref string) error {
	full, err := git.FullRefName(s.ops, task.ProjectRoot, ref)
	if err != nil || full == "" {
		return nil // not a branch: nothing to update from
	}
	name := strings.TrimPrefix(strings.TrimPrefix(full, "refs/heads/"), "refs/remotes/")
	return s.store.SetTaskBase(task.ID, name)
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
