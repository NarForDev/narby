package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/workspace"
)

// CopyPreview is what the repository copies into each new worktree now:
// the configured patterns and the files they find in its checkout.
type CopyPreview struct {
	Repo     int64    `json:"repo"`
	Patterns []string `json:"patterns"`
	workspace.CopyPlan
	Trusted bool `json:"trusted"`
}

type copyRunParams struct {
	Task  int64 `json:"task"`
	Force bool  `json:"force"` // replace files the worktree has already
}

func (s *supervisor) copyHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"copy.preview": with(s.previewCopy),
		"copy.run":     with(s.runCopy),
	}
}

func (s *supervisor) previewCopy(p repoParams) (any, error) {
	project, err := s.store.Project(p.Repo)
	if err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.Repo, err)
	}
	c, err := s.repoConfig(project.ID, project.Root)
	if err != nil {
		return nil, err
	}
	plan, err := workspace.PlanCopy(s.ops, project.Root, c.Shared.Copy)
	if err != nil {
		return nil, err
	}
	patterns := c.Shared.Copy
	if patterns == nil {
		patterns = []string{}
	}
	return CopyPreview{Repo: project.ID, Patterns: patterns, CopyPlan: plan, Trusted: s.trusted(project.ID, c.Shared.Digest())}, nil
}

// runCopy copies the repository's files into the task's worktree again,
// such as after the user changed .env. Like a script, it holds the task.
func (s *supervisor) runCopy(p copyRunParams) (any, error) {
	task, _, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	copyFiles, err := s.prepareCopy(task)
	if err != nil {
		return nil, err
	}
	if err := s.agents.Hold(task.ID); err != nil {
		return nil, translate(err)
	}
	defer s.agents.Release(task.ID)
	defer s.track()()
	result, err := copyFiles(p.Force)
	if err != nil {
		return nil, copyFailed(result, err, fmt.Sprintf("fix it and run `narby copy %d` again", task.ID))
	}
	if result == nil {
		return nil, ipc.Errorf("conflict", "repo %d copies no files; list them under \"copy\" in .narby/config.json", task.ProjectID)
	}
	return result, nil
}

// prepareCopy checks, before anything changes, that the task's repository
// files to copy can be copied: the configuration is valid and trusted, as
// the list arrives with the repository and copied files are put where the
// agent reads them. The returned function copies them into the task's
// worktree; it returns nil if the repository copies nothing, and with an
// error, what it copied before failing, if anything. The caller holds the
// task.
func (s *supervisor) prepareCopy(task store.Task) (func(force bool) (*workspace.CopyResult, error), error) {
	c, err := s.repoConfig(task.ProjectID, task.ProjectRoot)
	if err != nil {
		return nil, err
	}
	if len(c.Shared.Copy) == 0 {
		return func(bool) (*workspace.CopyResult, error) { return nil, nil }, nil
	}
	if !s.trusted(task.ProjectID, c.Shared.Digest()) {
		return nil, untrusted(task.ProjectID)
	}
	return func(force bool) (*workspace.CopyResult, error) {
		_, w, err := s.worktree(task.ID)
		if err != nil {
			return nil, err
		}
		plan, err := workspace.PlanCopy(s.ops, task.ProjectRoot, c.Shared.Copy)
		if err != nil {
			return nil, err
		}
		result, err := workspace.ApplyCopy(task.ProjectRoot, w.Path, plan.Files, force)
		return &result, err
	}, nil
}

// copyFailed is the error for a copy that failed: what was copied anyway,
// what was not and why, then what to do next.
func copyFailed(result *workspace.CopyResult, err error, next string) error {
	var ipcErr *ipc.Error
	if errors.As(err, &ipcErr) {
		return err
	}
	msg := err.Error()
	if result != nil && len(result.Copied) > 0 {
		msg = fmt.Sprintf("copied %s; %s", strings.Join(result.Copied, ", "), msg)
	}
	return ipc.Errorf("copy_failed", "%s; %s", msg, next)
}

// copyPatterns is the repository's copy list, or none if its configuration
// cannot be read: copies then block removal like other ignored files.
func (s *supervisor) copyPatterns(task store.Task) []string {
	c, err := s.repoConfig(task.ProjectID, task.ProjectRoot)
	if err != nil {
		return nil
	}
	return c.Shared.Copy
}
