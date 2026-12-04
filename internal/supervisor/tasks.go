package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/codex"
	"github.com/NarForDev/narby/internal/config"
	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/workspace"
)

// ProjectView is a registered repository; Missing is checked when read.
type ProjectView struct {
	store.Project
	Missing bool `json:"missing"`
}

// TaskView is a task with its latest workspace. Goal and Progress are set
// only by task.show. WorkspaceMissing is checked when read.
type TaskView struct {
	store.Task
	Workspace        *store.Workspace      `json:"workspace"`
	WorkspaceMissing bool                  `json:"workspace_missing"`
	Goal             *store.Goal           `json:"goal,omitempty"`
	Progress         []store.Note          `json:"progress,omitempty"`
	Running          bool                  `json:"running"`            // a turn is running
	Queued           int                   `json:"queued"`             // messages queued; set by task.list
	Blockers         []int64               `json:"blockers,omitempty"` // dependencies not done; set by task.list and task.show
	Settings         *TaskSettings         `json:"settings,omitempty"` // set by task.show
	Source           *store.TaskSource     `json:"source,omitempty"`   // set by task.show
	Copied           *workspace.CopyResult `json:"copied,omitempty"`   // set by task.start, if the repository copies files
	Notice           string                `json:"notice,omitempty"`   // set by task.start: what it did not do, such as run hooks
}

// FoundProject is the repository containing a directory: Root, and the
// registered repository there, if any.
type FoundProject struct {
	Root    string       `json:"root"`
	Project *ProjectView `json:"project"`
}

type idParams struct {
	ID int64 `json:"id"`
}

type projectAddParams struct {
	Path string `json:"path"`
}

type taskCreateParams struct {
	Project          int64    `json:"project"`
	Title            string   `json:"title"`
	Objective        string   `json:"objective"`
	Criteria         []string `json:"criteria"`
	Provider         string   `json:"provider"` // the agent the task's conversation is with; the default if ""
	Preset           string   `json:"preset"`   // a preset choosing the provider and settings instead
	agent.Settings            // for the task's turns; checked against the provider
	taskSourceParams          // a branch, pull request or issue the task starts from
}

type taskStartParams struct {
	ID   int64  `json:"id"`
	Base string `json:"base"`
}

type goalSetParams struct {
	ID        int64    `json:"id"`
	Objective string   `json:"objective"`
	Criteria  []string `json:"criteria"`
}

type workspaceRemoveParams struct {
	ID             int64 `json:"id"`
	DiscardIgnored bool  `json:"discard_ignored"`
	SkipCleanup    bool  `json:"skip_cleanup"` // remove without running, or trusting, the cleanup script
}

// diffParams select what to compare: by default the worktree with the
// task's base commit. At most one of Commit, Range and Worktree is set.
type diffParams struct {
	ID       int64  `json:"id"`
	Stat     bool   `json:"stat"`     // files only, without the patch
	Commit   string `json:"commit"`   // one commit's changes, against its first parent
	Range    string `json:"range"`    // "from..to": between two commits
	Worktree bool   `json:"worktree"` // uncommitted changes: the worktree against HEAD
}

// TaskDiff is what changed in a task's worktree: from the commit From to the
// commit To, or to the working tree if To is empty.
type TaskDiff struct {
	Task   int64  `json:"task"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	From   string `json:"from"`
	To     string `json:"to,omitempty"`
	git.Diff
}

type noteParams struct {
	ID   int64  `json:"id"`
	Note string `json:"note"`
}

const maxText = 2000

func (s *supervisor) taskHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"project.add":      with(s.addProject),
		"project.list":     func(json.RawMessage) (any, error) { return s.listProjects() },
		"project.remove":   with(s.removeProject),
		"project.find":     with(s.findProject),
		"task.create":      with(s.createTask),
		"task.list":        s.listTasksRequest,
		"task.show":        with(func(p idParams) (any, error) { return s.taskView(p.ID, true) }),
		"task.start":       with(s.startTask),
		"task.done":        with(s.finishTask),
		"goal.set":         with(s.setGoal),
		"goal.progress":    with(s.addProgress),
		"workspace.remove": with(s.removeWorkspace),
		"task.diff":        with(s.diffTask),
	}
}

// with decodes a handler's parameters.
func with[P any](handler func(P) (any, error)) func(json.RawMessage) (any, error) {
	return func(raw json.RawMessage) (any, error) {
		var p P
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return handler(p)
	}
}

func decode(raw json.RawMessage, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return ipc.Errorf("bad_request", "invalid parameters: %v", err)
	}
	return nil
}

func badRequest(format string, args ...any) error {
	return ipc.Errorf("bad_request", format, args...)
}

// translate maps domain errors to stable IPC error codes.
func translate(err error) error {
	var ipcErr *ipc.Error
	var gitErr *git.Error
	switch {
	case err == nil, errors.As(err, &ipcErr):
		return err
	case errors.Is(err, store.ErrNotFound):
		return ipc.Errorf("not_found", "%v", err)
	case errors.Is(err, workspace.ErrDirty):
		return ipc.Errorf("dirty", "%v", err)
	case errors.Is(err, workspace.ErrIgnored):
		return ipc.Errorf("ignored_files", "%v; commit them, delete them, or use --discard-ignored", err)
	case errors.Is(err, git.ErrHooksChanged):
		return ipc.Errorf("hooks_changed", "%v; Narby does not run hooks an agent could have written. Review the changes, then make them match the checkout, or run git in the worktree yourself", err)
	case errors.Is(err, store.ErrConflict), errors.Is(err, workspace.ErrConflict):
		// The code already says "conflict"; do not repeat it in the message.
		return ipc.Errorf("conflict", "%s", strings.TrimPrefix(err.Error(), workspace.ErrConflict.Error()+": "))
	case errors.As(err, &gitErr):
		return ipc.Errorf("git", "%v", err)
	case errors.Is(err, codex.ErrNotInstalled):
		return ipc.Errorf("codex_missing", "%v", err)
	case errors.Is(err, codex.ErrUnsupported):
		return ipc.Errorf("unsupported", "%v", err)
	case errors.Is(err, agent.ErrUnavailable):
		return ipc.Errorf("unavailable", "%v", err)
	case errors.Is(err, agent.ErrConflict):
		return ipc.Errorf("conflict", "%s", strings.Replace(err.Error(), agent.ErrConflict.Error()+": ", "", 1))
	case errors.Is(err, agent.ErrLagged):
		return ipc.Errorf("lagged", "%v", err)
	}
	return err
}

// missing reports a path that is known not to exist. A stat error such as
// permission denied is not reported as missing.
func missing(path string) bool {
	exists, err := workspace.PathExists(path)
	return err == nil && !exists
}

// repoRoot resolves a directory to the root of its git working tree.
func (s *supervisor) repoRoot(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", badRequest("path must be absolute: %q", path)
	}
	root, err := git.TopLevel(s.ops, path)
	if err != nil {
		return "", badRequest("%s is not a git working tree: %v", path, err)
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return root, nil
}

// findProject reports the repository containing a directory, registered or not.
func (s *supervisor) findProject(p projectAddParams) (any, error) {
	root, err := s.repoRoot(p.Path)
	if err != nil {
		return nil, err
	}
	projects, err := s.listProjects()
	if err != nil {
		return nil, err
	}
	found := FoundProject{Root: root}
	for i := range projects {
		if workspace.SamePath(projects[i].Root, root) {
			found.Project = &projects[i]
		}
	}
	return found, nil
}

func (s *supervisor) addProject(p projectAddParams) (any, error) {
	root, err := s.repoRoot(p.Path)
	if err != nil {
		return nil, err
	}
	if workspace.Within(root, s.ws.Root()) {
		return nil, badRequest("%s is a Narby task worktree, not a repository", root)
	}
	projects, err := s.store.Projects()
	if err != nil {
		return nil, err
	}
	for _, existing := range projects {
		if workspace.SamePath(existing.Root, root) {
			return nil, ipc.Errorf("conflict", "%s is already registered as repo %d", root, existing.ID)
		}
	}
	project, err := s.store.AddProject(filepath.Base(root), root, time.Now())
	return ProjectView{Project: project}, err
}

func (s *supervisor) listProjects() ([]ProjectView, error) {
	projects, err := s.store.Projects()
	if err != nil {
		return nil, err
	}
	views := make([]ProjectView, len(projects))
	for i, p := range projects {
		views[i] = ProjectView{Project: p, Missing: missing(p.Root)}
	}
	return views, nil
}

func (s *supervisor) removeProject(p idParams) (any, error) {
	deleted, sessions, err := s.store.RemoveProject(p.ID)
	if errors.Is(err, store.ErrConflict) {
		return nil, ipc.Errorf("conflict", "repo %d has task workspaces; remove them first", p.ID)
	}
	if err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.ID, err)
	}
	// The conversations are gone: delete what their providers kept of them.
	for _, rec := range sessions {
		for _, a := range providers(s.cfg) {
			if f, ok := a.(agent.Forgetter); ok && a.Name() == rec.Provider && rec.ThreadID != "" {
				if err := f.Forget(rec.ThreadID); err != nil {
					log.Printf("forget %s conversation of task %d: %v", rec.Provider, rec.TaskID, err)
				}
			}
		}
	}
	return map[string]int64{"deleted_tasks": deleted}, nil
}

func (s *supervisor) createTask(p taskCreateParams) (any, error) {
	title := strings.TrimSpace(p.Title)
	fromGitHub := p.FromPR != 0 || p.FromIssue != 0 // the pull request or issue can give the title
	if (title == "" && !fromGitHub) || utf8.RuneCountInString(title) > 200 {
		return nil, badRequest("title must be 1 to 200 characters")
	}
	goal, err := goalFrom(p.Objective, p.Criteria)
	if err != nil {
		return nil, err
	}
	if p.Preset != "" {
		preset, err := s.preset(p.Preset)
		if err != nil {
			return nil, err
		}
		if p.Provider != "" && p.Provider != preset.Provider {
			return nil, badRequest("preset %s is for %s, not %s", preset.Name, preset.Provider, p.Provider)
		}
		if p.Settings != (agent.Settings{}) {
			return nil, badRequest("--preset sets the model, effort and personality; give them without it, or change them later with `narby task set`")
		}
		p.Provider, p.Settings = preset.Provider, preset.Settings
	}
	provider := providers(s.cfg)[0]
	if p.Provider != "" {
		i := slices.IndexFunc(providers(s.cfg), func(a agent.Provider) bool { return a.Name() == p.Provider })
		if i < 0 {
			return nil, badRequest("unknown provider %q; use %s", p.Provider, providerNames(s.cfg))
		}
		provider = providers(s.cfg)[i]
	}
	settings, err := s.validSettings(provider, p.Settings)
	if err != nil {
		return nil, err
	}
	project, err := s.store.Project(p.Project)
	if err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.Project, err)
	}
	source, err := s.taskSource(project.Root, p.taskSourceParams)
	if err != nil {
		return nil, err
	}
	if title == "" {
		if title = sourceTitle(source); title == "" {
			return nil, badRequest("title must be 1 to 200 characters")
		}
	}
	// The session records which agent the task uses and its settings; with
	// neither chosen, the first turn starts it with the defaults.
	session := ""
	if p.Provider != "" || settings != (agent.Settings{}) {
		session = provider.Name()
	}
	id, err := s.store.CreateTaskWithSession(p.Project, title, slugify(title), goal, session, settings, time.Now())
	if err != nil {
		return nil, err
	}
	if source != nil {
		if err := s.store.SetTaskSource(id, *source); err != nil {
			return nil, fmt.Errorf("task %d was created, but where it came from was not recorded: %w", id, err)
		}
	}
	return s.taskView(id, true)
}

func goalFrom(objective string, criteria []string) (store.Goal, error) {
	goal := store.Goal{Objective: strings.TrimSpace(objective)}
	if len(goal.Objective) > maxText {
		return goal, badRequest("objective is longer than %d bytes", maxText)
	}
	for _, c := range criteria {
		c = strings.TrimSpace(c)
		if c == "" || len(c) > maxText {
			return goal, badRequest("each criterion must be 1 to %d bytes", maxText)
		}
		goal.Criteria = append(goal.Criteria, store.Criterion{Text: c})
	}
	return goal, nil
}

// slugify makes the branch-safe part of a task's branch name: lowercase ASCII
// letters, digits and single dashes, at most 40 characters.
func slugify(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if b.Len() >= 40 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	if slug := strings.Trim(b.String(), "-"); slug != "" {
		return slug
	}
	return "task"
}

// taskListParams are optional: without them, archived tasks are left out.
type taskListParams struct {
	Archived bool   `json:"archived"` // list only archived tasks
	Label    string `json:"label"`    // only tasks with this label
	Sort     string `json:"sort"`     // "id" (the default) or "priority": highest first
}

func (s *supervisor) listTasksRequest(raw json.RawMessage) (any, error) {
	var p taskListParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
	}
	if p.Sort != "" && p.Sort != "id" && p.Sort != "priority" {
		return nil, badRequest("sort must be id or priority")
	}
	views, err := s.listTasks()
	if err != nil {
		return nil, err
	}
	states := map[int64]string{}
	for _, v := range views {
		states[v.ID] = v.State
	}
	label := strings.ToLower(strings.TrimSpace(p.Label))
	selected := []TaskView{}
	for _, v := range views {
		if (v.ArchivedAt != nil) == p.Archived && (label == "" || slices.Contains(v.Labels, label)) {
			v.Blockers = blockers(v.DependsOn, func(id int64) string { return states[id] })
			selected = append(selected, v)
		}
	}
	if p.Sort == "priority" {
		slices.SortStableFunc(selected, func(a, b TaskView) int { return b.Priority - a.Priority })
	}
	return selected, nil
}

func (s *supervisor) listTasks() ([]TaskView, error) {
	tasks, err := s.store.Tasks()
	if err != nil {
		return nil, err
	}
	latest, err := s.store.LatestWorkspaces()
	if err != nil {
		return nil, err
	}
	queued, err := s.store.QueueCounts()
	if err != nil {
		return nil, err
	}
	views := make([]TaskView, 0, len(tasks))
	for _, t := range tasks {
		view := TaskView{Task: t, Running: s.agents.Running(t.ID), Queued: queued[t.ID]}
		if w, ok := latest[t.ID]; ok {
			view.Workspace = &w
			view.WorkspaceMissing = w.State == "ready" && missing(w.Path)
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *supervisor) taskView(id int64, detail bool) (TaskView, error) {
	task, err := s.store.Task(id)
	if err != nil {
		return TaskView{}, fmt.Errorf("task %d: %w", id, err)
	}
	view, err := s.withWorkspace(task)
	if err != nil || !detail {
		return view, err
	}
	goal, err := s.store.Goal(id)
	if err != nil {
		return TaskView{}, err
	}
	view.Goal = &goal
	states := map[int64]string{}
	for _, d := range task.DependsOn {
		dep, err := s.store.Task(d)
		if err != nil {
			return TaskView{}, fmt.Errorf("task %d's dependency %d: %w", id, d, err)
		}
		states[d] = dep.State
	}
	view.Blockers = blockers(task.DependsOn, func(id int64) string { return states[id] })
	settings, err := s.taskSettings(id)
	if err != nil {
		return TaskView{}, err
	}
	view.Settings = &settings
	if src, ok, err := s.store.TaskSource(id); err != nil {
		return TaskView{}, err
	} else if ok {
		view.Source = &src
	}
	view.Progress, err = s.store.Progress(id)
	return view, err
}

func (s *supervisor) withWorkspace(task store.Task) (TaskView, error) {
	view := TaskView{Task: task, Running: s.agents.Running(task.ID)}
	w, ok, err := s.store.LatestWorkspace(task.ID)
	if err != nil || !ok {
		return view, err
	}
	view.Workspace = &w
	view.WorkspaceMissing = w.State == "ready" && missing(w.Path)
	return view, nil
}

func (s *supervisor) startTask(p taskStartParams) (any, error) {
	task, err := s.store.Task(p.ID)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.ID, err)
	}
	if task.State != "backlog" {
		return nil, ipc.Errorf("conflict", "task %d is %s; only backlog tasks can start", task.ID, task.State)
	}
	if exists, err := workspace.PathExists(task.ProjectRoot); err != nil {
		return nil, err
	} else if !exists {
		return nil, ipc.Errorf("conflict", "repository %s is missing", task.ProjectRoot)
	}
	src, _, err := s.store.TaskSource(task.ID)
	if err != nil {
		return nil, err
	}
	if p.Base == "" && src.StartRef == "" {
		if p.Base, _, err = s.stackBase(task.ID); err != nil { // a stacked task starts from its parent
			return nil, err
		}
	}
	if p.Base == "" {
		p.Base = cmp(src.StartRef, "HEAD") // a branch, pull request or issue task's own start
	} else if src.Kind == "pr" {
		return nil, badRequest("task %d starts from pull request #%d's head; --base does not apply", task.ID, src.Number)
	}
	copyFiles, err := s.prepareCopy(task)
	if err != nil {
		return nil, err
	}
	setup, err := s.lifecycle(task, config.Setup)
	if err != nil {
		return nil, err
	}
	if err := s.agents.Hold(task.ID); err != nil {
		return nil, err
	}
	defer s.agents.Release(task.ID)
	defer s.track()()
	if _, err := s.ws.Create(s.ops, task, p.Base); err != nil {
		return nil, err
	}
	if err := s.recordBase(task, p.Base); err != nil {
		return nil, err
	}
	copied, err := copyFiles(false) // before setup, which may read them
	if err != nil {
		next := fmt.Sprintf("the worktree is ready; fix it and run `narby copy %d`", task.ID)
		if _, _, ok, _ := s.script(task, config.Setup); ok {
			next = fmt.Sprintf("the worktree is ready, but setup did not run; fix it, then run `narby copy %d` and `narby run %d setup`", task.ID, task.ID)
		}
		return nil, copyFailed(copied, err, next)
	}
	if err := setup(); err != nil {
		return nil, err
	}
	view, err := s.taskView(task.ID, false)
	if err == nil {
		view.Copied = copied
		if hooks, _ := git.CheckoutHooksPath(s.ops, task.ProjectRoot); hooks != "" {
			view.Notice = fmt.Sprintf("git hooks in %s (core.hooksPath) did not run while the worktree was created: they come from the branch checked out", hooks)
		}
	}
	return view, err
}

func (s *supervisor) finishTask(p idParams) (any, error) {
	if err := s.agents.Hold(p.ID); err != nil {
		return nil, err
	}
	defer s.agents.Release(p.ID)
	if err := s.store.FinishTask(p.ID, time.Now()); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.ID, err)
	}
	return s.taskView(p.ID, false)
}

func (s *supervisor) setGoal(p goalSetParams) (any, error) {
	goal, err := goalFrom(p.Objective, p.Criteria)
	if err != nil {
		return nil, err
	}
	if err := s.store.SetGoal(p.ID, goal, time.Now()); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.ID, err)
	}
	return s.taskView(p.ID, true)
}

func (s *supervisor) addProgress(p noteParams) (any, error) {
	note := strings.TrimSpace(p.Note)
	if note == "" || len(note) > maxText {
		return nil, badRequest("note must be 1 to %d bytes", maxText)
	}
	if err := s.store.AddProgress(p.ID, note, time.Now()); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.ID, err)
	}
	return s.taskView(p.ID, true)
}

func (s *supervisor) removeWorkspace(p workspaceRemoveParams) (any, error) {
	task, err := s.store.Task(p.ID)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.ID, err)
	}
	cleanup := func() error { return nil }
	if !p.SkipCleanup {
		if cleanup, err = s.lifecycle(task, config.Cleanup); err != nil {
			var e *ipc.Error
			if errors.As(err, &e) && (e.Code == "untrusted" || e.Code == "bad_config") {
				err = ipc.Errorf(e.Code, "%s; or remove the worktree without running cleanup: --skip-cleanup", e.Message)
			}
			return nil, err
		}
	}
	if err := s.agents.Hold(task.ID); err != nil {
		return nil, err
	}
	defer s.agents.Release(task.ID)
	defer s.track()()
	// Cleanup runs only if the worktree can then be removed. Unchanged
	// copies of the checkout's files do not stop it.
	copied := s.copyPatterns(task)
	if err := s.ws.CheckRemovable(s.ops, task, p.DiscardIgnored, copied); err != nil {
		return nil, err
	}
	if err := cleanup(); err != nil {
		return nil, err
	}
	if err := s.ws.Remove(s.ops, task, p.DiscardIgnored, copied); err != nil {
		return nil, err
	}
	return s.taskView(task.ID, false)
}

// diffTask compares the task's worktree with the commit it started from, or
// what diffParams selects. Attributes are always read from the base commit,
// which the agent cannot have written.
func (s *supervisor) diffTask(p diffParams) (any, error) {
	_, w, err := s.worktree(p.ID)
	if err != nil {
		return nil, err
	}
	selected := 0
	for _, set := range []bool{p.Commit != "", p.Range != "", p.Worktree} {
		if set {
			selected++
		}
	}
	if selected > 1 {
		return nil, badRequest("choose at most one of a commit, a range and the worktree")
	}
	r := TaskDiff{Task: p.ID, Branch: w.Branch, Base: w.BaseCommit, From: w.BaseCommit}
	switch {
	case p.Commit != "":
		if r.To, err = s.commit(w.Path, p.Commit); err == nil {
			r.From, err = git.Parent(s.ops, w.Path, r.To)
		}
	case p.Range != "":
		from, to, ok := strings.Cut(p.Range, "..")
		if !ok || from == "" || to == "" || strings.HasPrefix(to, ".") {
			return nil, badRequest("a range is <from>..<to>, such as main..HEAD")
		}
		if r.From, err = s.commit(w.Path, from); err == nil {
			r.To, err = s.commit(w.Path, to)
		}
	case p.Worktree:
		r.From, err = s.commit(w.Path, "HEAD")
	}
	if err != nil {
		return nil, err
	}
	if r.To == "" {
		r.Diff, err = git.DiffWorktree(s.ops, w.Path, r.From, w.BaseCommit, !p.Stat)
	} else {
		r.Diff, err = git.DiffCommits(s.ops, w.Path, r.From, r.To, w.BaseCommit, !p.Stat)
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

// commit resolves ref in dir, reporting an unknown commit as not found.
func (s *supervisor) commit(dir, ref string) (string, error) {
	id, err := git.ResolveCommit(s.ops, dir, ref)
	if errors.Is(err, git.ErrNoCommit) {
		return "", ipc.Errorf("not_found", "%v", err)
	}
	return id, err
}
