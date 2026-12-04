package supervisor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/config"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/scripts"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/transcript"
)

// minDigest is how much of a digest the user must quote to trust scripts.
const minDigest = 12

// failureTail is how many lines of a failed setup or cleanup an error shows.
const failureTail = 20

// RepoScripts is what a repository's scripts run: review it before trusting.
// Env is the shared environment; local values are the user's own.
type RepoScripts struct {
	Repo    int64             `json:"repo"`
	Scripts []ScriptView      `json:"scripts"`
	Env     map[string]string `json:"env"`
	Copy    []string          `json:"copy,omitempty"` // files copied into each new worktree
	Digest  string            `json:"digest"`
	Trusted bool              `json:"trusted"`
}

type ScriptView struct {
	Name string `json:"name"`
	config.Script
}

// ScriptRun is how one run of a script ended.
type ScriptRun struct {
	Task       int64  `json:"task"`
	Script     string `json:"script"`
	State      string `json:"state"` // passed, failed, timed_out or error
	ExitCode   *int   `json:"exit_code"`
	Output     string `json:"output"`
	DurationMS int64  `json:"duration_ms"`
}

type scriptTrustParams struct {
	Repo   int64  `json:"repo"`
	Digest string `json:"digest"` // what the user reviewed: at least minDigest characters of it
}

type scriptRunParams struct {
	Task int64  `json:"task"`
	Name string `json:"name"`
}

func (s *supervisor) scriptHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"script.list":  with(s.listScripts),
		"script.trust": with(s.trustScripts),
		"script.run":   with(s.runScript),
	}
}

// trustPath records the digest of the scripts the user trusted. Scripts
// arrive with the repository, so none run until the user has reviewed them.
func (s *supervisor) trustPath(repo int64) string {
	return filepath.Join(s.cfg.Dir, "repos", strconv.FormatInt(repo, 10), "trusted-scripts")
}

func (s *supervisor) trusted(repo int64, digest string) bool {
	data, err := os.ReadFile(s.trustPath(repo))
	return err == nil && digest != "" && strings.TrimSpace(string(data)) == digest
}

// untrusted is the error for scripts, or files to copy, not yet trusted.
func untrusted(repo int64) error {
	return ipc.Errorf("untrusted",
		"repo %d's scripts or files to copy are new or changed; review them with `narby scripts %d`, then trust them with `narby scripts trust %d <digest>`, quoting the digest it shows",
		repo, repo, repo)
}

func (s *supervisor) listScripts(p repoParams) (any, error) {
	project, err := s.store.Project(p.Repo)
	if err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.Repo, err)
	}
	c, err := s.repoConfig(project.ID, project.Root)
	if err != nil {
		return nil, err
	}
	view := RepoScripts{Repo: project.ID, Scripts: []ScriptView{}, Env: c.Shared.Env, Copy: c.Shared.Copy, Digest: c.Shared.Digest()}
	view.Trusted = s.trusted(project.ID, view.Digest)
	for name, script := range c.Shared.Scripts {
		view.Scripts = append(view.Scripts, ScriptView{Name: name, Script: script})
	}
	slices.SortFunc(view.Scripts, func(a, b ScriptView) int { return strings.Compare(a.Name, b.Name) })
	return view, nil
}

func (s *supervisor) trustScripts(p scriptTrustParams) (any, error) {
	view, err := s.listScripts(repoParams{Repo: p.Repo})
	if err != nil {
		return nil, err
	}
	scripts := view.(RepoScripts)
	if scripts.Digest == "" {
		return nil, ipc.Errorf("conflict", "repo %d has no scripts or files to copy", p.Repo)
	}
	if len(p.Digest) < minDigest {
		return nil, badRequest("quote at least %d characters of the digest `narby scripts %d` shows", minDigest, p.Repo)
	}
	if !strings.HasPrefix(scripts.Digest, strings.ToLower(p.Digest)) {
		return nil, ipc.Errorf("conflict", "repo %d's scripts changed since you reviewed them; review them again", p.Repo)
	}
	path := s.trustPath(p.Repo)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(scripts.Digest+"\n"), 0o600); err != nil {
		return nil, err
	}
	scripts.Trusted = true
	return scripts, nil
}

// script returns the named script of the task's repository with the
// environment it runs in, once the user has trusted the scripts. ok is false
// if the repository has no script by that name.
func (s *supervisor) script(task store.Task, name string) (script config.Script, env map[string]string, ok bool, err error) {
	c, err := s.repoConfig(task.ProjectID, task.ProjectRoot)
	if err != nil {
		return script, nil, false, err
	}
	if script, ok = c.Shared.Scripts[name]; !ok {
		return script, nil, false, nil
	}
	if !s.trusted(task.ProjectID, c.Shared.Digest()) {
		return script, nil, true, untrusted(task.ProjectID)
	}
	return script, c.Env(), true, nil
}

// execScript runs a script in the task's worktree. The caller holds the task.
func (s *supervisor) execScript(task store.Task, name string, script config.Script, env map[string]string) (ScriptRun, error) {
	_, w, err := s.worktree(task.ID)
	if err != nil {
		return ScriptRun{}, err
	}
	dir, err := scriptDir(w.Path, script.Dir)
	if err != nil {
		return ScriptRun{}, err
	}
	// Hold the directory while the script runs (Windows only), then check
	// again that it is the one the worktree leads to: it may have been
	// replaced before the hold.
	held, err := holdDir(dir)
	if err != nil {
		return ScriptRun{}, ipc.Errorf("script_failed", "the script's directory %s: %v", script.Dir, err)
	}
	if held != nil {
		defer held.Close()
		again, err := scriptDir(w.Path, script.Dir)
		if err != nil {
			return ScriptRun{}, err
		}
		heldInfo, err1 := held.Stat()
		info, err2 := os.Stat(again)
		if err1 != nil || err2 != nil || !os.SameFile(heldInfo, info) {
			return ScriptRun{}, ipc.Errorf("script_failed", "the script's directory %s changed while it was checked", script.Dir)
		}
	}
	environ := os.Environ()
	for k, v := range env {
		environ = append(environ, k+"="+v)
	}
	environ = append(environ,
		"NARBY_TASK="+strconv.FormatInt(task.ID, 10), "NARBY_REPO="+strconv.FormatInt(task.ProjectID, 10),
		"NARBY_REPO_ROOT="+task.ProjectRoot, "NARBY_WORKTREE="+w.Path)
	result := scripts.Run(s.ops, scripts.Command{
		Argv: script.Command, Dir: dir, Env: environ, Timeout: script.TimeoutDuration(),
	})
	return ScriptRun{
		Task: task.ID, Script: name, State: result.State, ExitCode: result.ExitCode,
		Output: result.Output, DurationMS: result.Duration.Milliseconds(),
	}, nil
}

// scriptDir resolves a script's directory in the worktree. The agent can
// replace it with a symlink, so the real path must stay in the worktree.
func scriptDir(worktree, dir string) (string, error) {
	if dir == "" {
		return worktree, nil
	}
	// os.Root refuses links, Windows junctions included, that lead out of
	// the worktree; filepath.EvalSymlinks does not follow junctions.
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Stat(dir)
	if err != nil {
		return "", ipc.Errorf("script_failed", "the script's directory %s leads outside the worktree or is missing: %v", dir, err)
	}
	if !info.IsDir() {
		return "", ipc.Errorf("script_failed", "the script's directory %s is not a directory", dir)
	}
	// Run in the real directory, links resolved, so a link swapped in after
	// the check above cannot redirect the script (a junction swapped in is
	// prevented only on Windows, by execScript's hold). Keep the joined path only if it cannot be resolved.
	joined := filepath.Join(worktree, dir)
	real, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return joined, nil
	}
	if realWorktree, err := filepath.EvalSymlinks(worktree); err == nil {
		if rel, err := filepath.Rel(realWorktree, real); err != nil || !filepath.IsLocal(rel) && rel != "." {
			return "", ipc.Errorf("script_failed", "the script's directory %s leads outside the worktree", dir)
		}
	}
	return real, nil
}

// runScript runs a named script in the task's worktree and streams its
// result. Like checks, it holds the task: no agent turn starts meanwhile.
func (s *supervisor) runScript(p scriptRunParams) (any, error) {
	task, _, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	script, env, ok, err := s.script(task, p.Name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ipc.Errorf("not_found", "repo %d has no script named %q", task.ProjectID, p.Name)
	}
	return ipc.Stream(func(send func(any) error) error {
		if err := s.agents.Hold(task.ID); err != nil {
			return translate(err)
		}
		defer s.agents.Release(task.ID)
		defer s.track()()
		run, err := s.execScript(task, p.Name, script, env)
		if err != nil {
			return translate(err)
		}
		return send(run)
	}), nil
}

// lifecycle prepares the repository's setup or cleanup script for a task.
// It fails now if the script cannot run (untrusted, invalid configuration),
// so the caller can refuse before changing anything. The returned function
// runs it, if there is one and the worktree is ready; the caller holds the
// task. A run that does not pass is an error carrying the end of its output.
func (s *supervisor) lifecycle(task store.Task, name string) (func() error, error) {
	script, env, ok, err := s.script(task, name)
	if err != nil || !ok {
		return func() error { return nil }, err
	}
	return func() error {
		if _, _, err := s.worktree(task.ID); err != nil {
			return nil // nothing to set up or clean up
		}
		run, err := s.execScript(task, name, script, env)
		if err != nil || run.State == "passed" {
			return err
		}
		next := fmt.Sprintf("the worktree is ready; fix it and run `narby run %d setup`", task.ID)
		if name == config.Cleanup {
			next = "the worktree was not removed"
		}
		took := (time.Duration(run.DurationMS) * time.Millisecond).Round(time.Second)
		msg := fmt.Sprintf("%s %s after %s; %s", name, run.Outcome(), took, next)
		if tail := lastLines(run.Output, failureTail); strings.TrimSpace(tail) != "" {
			msg += ":\n" + tail
		}
		return ipc.Errorf("script_failed", "%s", msg)
	}, nil
}

// Outcome describes how the run ended, such as "failed (exit 1)".
func (run ScriptRun) Outcome() string {
	switch {
	case run.State == "failed" && run.ExitCode != nil:
		return fmt.Sprintf("failed (exit %d)", *run.ExitCode)
	case run.State == "timed_out":
		return "timed out"
	case run.State == "error":
		return "could not run"
	}
	return run.State
}

func lastLines(output string, n int) string {
	lines := strings.Split(strings.TrimRight(transcript.Clean(output), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
