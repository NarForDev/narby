package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/checks"
	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

const (
	defaultCheckTimeout = 10 * time.Minute
	maxCheckTimeout     = 2 * time.Hour
	maxArgs             = 100
	maxArg              = 4096
)

var checkName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

type checkAddParams struct {
	Repo      int64    `json:"repo"`
	Name      string   `json:"name"`
	Argv      []string `json:"argv"`
	TimeoutMS int64    `json:"timeout_ms"` // 0 for the default
}

type repoParams struct {
	Repo int64 `json:"repo"`
}

type checkRunParams struct {
	Task  int64    `json:"task"`
	Names []string `json:"names"` // empty for every check
}

// CheckStatus is a check and its latest run on a task, if any. Stale means
// the worktree changed since that run.
type CheckStatus struct {
	store.Check
	Run   *store.CheckRun `json:"run"`
	Stale bool            `json:"stale"`
}

func (s *supervisor) checkHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"check.add":     with(s.addCheck),
		"check.list":    with(s.listChecks),
		"check.remove":  with(s.removeCheck),
		"check.run":     with(s.runChecks),
		"check.results": with(s.checkResults),
	}
}

func (s *supervisor) addCheck(p checkAddParams) (any, error) {
	if !checkName.MatchString(p.Name) {
		return nil, badRequest("check names are 1 to 40 letters, digits, '.', '_' or '-', starting with a letter or digit")
	}
	if len(p.Argv) == 0 || len(p.Argv) > maxArgs || strings.TrimSpace(p.Argv[0]) == "" {
		return nil, badRequest("a check is a command and up to %d arguments", maxArgs-1)
	}
	for _, arg := range p.Argv {
		if len(arg) > maxArg || strings.ContainsRune(arg, 0) {
			return nil, badRequest("each argument must be at most %d bytes, without NUL", maxArg)
		}
	}
	timeout := time.Duration(p.TimeoutMS) * time.Millisecond
	if timeout == 0 {
		timeout = defaultCheckTimeout
	}
	if timeout < time.Second || timeout > maxCheckTimeout {
		return nil, badRequest("timeout must be between 1s and %s", maxCheckTimeout)
	}
	c, err := s.store.AddCheck(p.Repo, p.Name, p.Argv, timeout.Milliseconds(), time.Now())
	if errors.Is(err, store.ErrConflict) {
		return nil, ipc.Errorf("conflict", "repo %d already has a check named %s", p.Repo, p.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.Repo, err)
	}
	return c, nil
}

func (s *supervisor) listChecks(p repoParams) (any, error) {
	if _, err := s.store.Project(p.Repo); err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.Repo, err)
	}
	return s.store.Checks(p.Repo)
}

func (s *supervisor) removeCheck(p idParams) (any, error) {
	c, err := s.store.Check(p.ID)
	if err != nil {
		return nil, fmt.Errorf("check %d: %w", p.ID, err)
	}
	if err := s.store.RemoveCheck(p.ID); err != nil {
		return nil, fmt.Errorf("check %d: %w", p.ID, err)
	}
	return c, nil
}

// worktree returns the task and its ready worktree.
func (s *supervisor) worktree(taskID int64) (store.Task, store.Workspace, error) {
	task, err := s.store.Task(taskID)
	if err != nil {
		return task, store.Workspace{}, fmt.Errorf("task %d: %w", taskID, err)
	}
	w, ok, err := s.store.LatestWorkspace(taskID)
	if err != nil {
		return task, w, err
	}
	if !ok || w.State != "ready" {
		return task, w, ipc.Errorf("conflict", "task %d has no worktree; start it with `narby task start %d`", taskID, taskID)
	}
	if missing(w.Path) {
		return task, w, ipc.Errorf("conflict", "task %d's worktree %s is missing", taskID, w.Path)
	}
	return task, w, nil
}

// runChecks runs the named checks (all if none) one at a time in the task's
// worktree, streaming each result as it finishes. The task is held for the
// run: no agent turn starts, and the worktree is not removed, until it ends.
// If the client goes away, the checks after the current one are skipped.
func (s *supervisor) runChecks(p checkRunParams) (any, error) {
	task, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	all, err := s.store.Checks(task.ProjectID)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, ipc.Errorf("conflict", "repo %d has no checks; add one with `narby check add %d <name> -- <command>`", task.ProjectID, task.ProjectID)
	}
	selected := all
	if len(p.Names) > 0 {
		byName := map[string]store.Check{}
		for _, c := range all {
			byName[c.Name] = c
		}
		selected = nil
		for _, name := range p.Names {
			c, ok := byName[name]
			if !ok {
				return nil, ipc.Errorf("not_found", "repo %d has no check named %q", task.ProjectID, name)
			}
			selected = append(selected, c)
		}
	}
	return ipc.Stream(func(send func(any) error) error {
		if err := s.agents.Hold(task.ID); err != nil {
			return translate(err)
		}
		defer s.agents.Release(task.ID)
		defer s.track()()
		for _, c := range selected {
			run, err := s.runCheck(task.ID, w.Path, c)
			if err != nil {
				return translate(err)
			}
			if err := send(run); err != nil {
				return err
			}
		}
		return nil
	}), nil
}

func (s *supervisor) runCheck(taskID int64, path string, c store.Check) (store.CheckRun, error) {
	fingerprint, err := git.Fingerprint(s.ops, path)
	if err != nil {
		return store.CheckRun{}, err
	}
	started := time.Now()
	result := checks.Run(s.ops, path, c.Argv, time.Duration(c.TimeoutMS)*time.Millisecond)
	run := store.CheckRun{
		CheckID: c.ID, CheckName: c.Name, TaskID: taskID, State: result.State, ExitCode: result.ExitCode,
		Output: result.Output, Fingerprint: fingerprint, StartedAt: started, DurationMS: result.Duration.Milliseconds(),
	}
	run.ID, err = s.store.AddCheckRun(run)
	return run, err
}

// checkResults lists the repository's checks with each one's latest run on
// the task.
func (s *supervisor) checkResults(p taskParams) (any, error) {
	task, err := s.store.Task(p.Task)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	all, err := s.store.Checks(task.ProjectID)
	if err != nil {
		return nil, err
	}
	runs, err := s.store.LatestCheckRuns(task.ID)
	if err != nil {
		return nil, err
	}
	latest := map[int64]store.CheckRun{}
	for _, r := range runs {
		latest[r.CheckID] = r
	}
	current := "" // the worktree's fingerprint; empty if it has none
	if len(runs) > 0 {
		if _, w, err := s.worktree(task.ID); err == nil {
			if current, err = git.Fingerprint(s.ops, w.Path); err != nil {
				return nil, err
			}
		}
	}
	statuses := make([]CheckStatus, len(all))
	for i, c := range all {
		statuses[i] = CheckStatus{Check: c}
		if r, ok := latest[c.ID]; ok {
			statuses[i].Run, statuses[i].Stale = &r, r.Fingerprint != current
		}
	}
	return statuses, nil
}
