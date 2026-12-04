package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/config"
	"github.com/NarForDev/narby/internal/git"
)

func runScript(t *testing.T, dir string, p scriptRunParams) (ScriptRun, error) {
	t.Helper()
	client, err := Connect(context.Background(), dir, "test", func() error { return nil })
	must(t, err)
	defer client.Close()
	var run ScriptRun
	err = client.Stream(context.Background(), "script.run", p, func(raw json.RawMessage) error {
		return json.Unmarshal(raw, &run)
	})
	return run, err
}

func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(content), 0o600))
}

func tags(t *testing.T, repo string) string {
	t.Helper()
	out, err := git.Run(context.Background(), repo, git.DefaultTimeout, "tag", "--list")
	must(t, err)
	return strings.Join(strings.Fields(string(out)), " ")
}

// The scripts are git commands so that they run on every OS: tags show that
// setup and cleanup ran, and `git var GIT_AUTHOR_IDENT` echoes the env.
const scriptsConfig = `{"version": 1, "env": {"GIT_AUTHOR_NAME": "Shared Name"}, "scripts": {
	"setup": {"command": ["git", "tag", "setup-ran"]},
	"cleanup": {"command": ["git", "tag", "cleanup-ran"]},
	"whoami": {"command": ["git", "var", "GIT_AUTHOR_IDENT"], "timeout": "1m"}}}`

func TestScriptsOverIPC(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var c RepoConfig
	must(t, call(t, dir, "config.show", repoParams{Repo: project.ID}, &c))
	writeConfig(t, c.SharedPath, scriptsConfig)
	writeConfig(t, c.LocalPath, `{"version": 1, "env": {"GIT_AUTHOR_EMAIL": "local@example.com"}}`)
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))

	// Nothing runs, and no worktree is created, until the scripts are trusted.
	if err := call(t, dir, "task.start", taskStartParams{ID: task.ID}, nil); errCode(err) != "untrusted" || !strings.Contains(err.Error(), "narby scripts trust") {
		t.Fatalf("untrusted start: %v", err)
	}
	must(t, call(t, dir, "task.show", idParams{ID: task.ID}, &task))
	if task.State != "backlog" || task.Workspace != nil {
		t.Fatalf("start went ahead: %+v", task)
	}
	var scripts RepoScripts
	must(t, call(t, dir, "script.list", repoParams{Repo: project.ID}, &scripts))
	if scripts.Trusted || len(scripts.Scripts) != 3 || scripts.Scripts[0].Name != "cleanup" || scripts.Env["GIT_AUTHOR_NAME"] != "Shared Name" || len(scripts.Env) != 1 {
		t.Fatalf("list: %+v", scripts)
	}
	for digest, code := range map[string]string{"": "bad_request", scripts.Digest[:minDigest-1]: "bad_request", strings.Repeat("0", minDigest): "conflict"} {
		if err := call(t, dir, "script.trust", scriptTrustParams{Repo: project.ID, Digest: digest}, nil); errCode(err) != code {
			t.Fatalf("trust %q: %v", digest, err)
		}
	}
	must(t, call(t, dir, "script.trust", scriptTrustParams{Repo: project.ID, Digest: strings.ToUpper(scripts.Digest[:minDigest])}, &scripts))
	if !scripts.Trusted {
		t.Fatal("not trusted")
	}

	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if got := tags(t, project.Root); got != "setup-ran" {
		t.Fatalf("after start, tags %q", got)
	}
	run, err := runScript(t, dir, scriptRunParams{Task: task.ID, Name: "whoami"})
	must(t, err)
	if run.State != "passed" || !strings.HasPrefix(run.Output, "Shared Name <local@example.com>") || run.Script != "whoami" {
		t.Fatalf("whoami: %+v", run)
	}
	if _, err := runScript(t, dir, scriptRunParams{Task: task.ID, Name: "nope"}); errCode(err) != "not_found" {
		t.Fatalf("unknown script: %v", err)
	}

	// A change to the scripts needs trusting again; a failing cleanup keeps
	// the worktree.
	writeConfig(t, c.SharedPath, strings.Replace(scriptsConfig, `"tag", "cleanup-ran"`, `"no-such-command"`, 1))
	if _, err := runScript(t, dir, scriptRunParams{Task: task.ID, Name: "whoami"}); errCode(err) != "untrusted" {
		t.Fatalf("changed scripts: %v", err)
	}
	must(t, call(t, dir, "script.list", repoParams{Repo: project.ID}, &scripts))
	must(t, call(t, dir, "script.trust", scriptTrustParams{Repo: project.ID, Digest: scripts.Digest}, nil))
	err = call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID}, nil)
	if errCode(err) != "script_failed" || !strings.Contains(err.Error(), "cleanup failed (exit 1)") ||
		!strings.Contains(err.Error(), "not removed") || !strings.Contains(err.Error(), "no-such-command") {
		t.Fatalf("failing cleanup: %v", err)
	}
	if missing(task.Workspace.Path) {
		t.Fatal("worktree removed despite failed cleanup")
	}
	// Cleanup does not run when the worktree could not be removed anyway.
	stray := filepath.Join(task.Workspace.Path, "stray.txt")
	must(t, os.WriteFile(stray, []byte("x"), 0o600))
	if err := call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID}, nil); errCode(err) != "dirty" {
		t.Fatalf("dirty remove: %v", err)
	}
	must(t, os.Remove(stray))

	writeConfig(t, c.SharedPath, scriptsConfig)
	must(t, call(t, dir, "script.list", repoParams{Repo: project.ID}, &scripts))
	must(t, call(t, dir, "script.trust", scriptTrustParams{Repo: project.ID, Digest: scripts.Digest}, nil))
	must(t, call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID}, nil))
	if got := tags(t, project.Root); got != "cleanup-ran setup-ran" || !missing(task.Workspace.Path) {
		t.Fatalf("after remove, tags %q", got)
	}
}

func TestStartWithoutScriptsNeedsNoTrust(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	writeConfig(t, filepath.Join(project.Root, config.Path), `{"version": 1, "scripts": {"lint": {"command": ["git", "status"]}}}`)
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	// Untrusted scripts block only what would run: there is no setup here.
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if _, err := runScript(t, dir, scriptRunParams{Task: task.ID, Name: "lint"}); errCode(err) != "untrusted" {
		t.Fatalf("untrusted run: %v", err)
	}
	must(t, call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID}, nil))
}

// TestUntrustedCleanupCanBeSkipped: an untrusted cleanup script does not
// force the user to trust it just to remove a worktree.
func TestUntrustedCleanupCanBeSkipped(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	writeConfig(t, filepath.Join(project.Root, config.Path), `{"version": 1, "scripts": {"cleanup": {"command": ["git", "tag", "cleanup-ran"]}}}`)
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if err := call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID}, nil); errCode(err) != "untrusted" || !strings.Contains(err.Error(), "--skip-cleanup") {
		t.Fatalf("untrusted remove: %v", err)
	}
	must(t, call(t, dir, "workspace.remove", workspaceRemoveParams{ID: task.ID, SkipCleanup: true}, nil))
	if got := tags(t, project.Root); got != "" || !missing(task.Workspace.Path) {
		t.Fatalf("after remove, tags %q", got)
	}
}

// TestScriptDirStaysInTheWorktree: the agent can turn a script's directory
// into a symlink; the script must not then run elsewhere.
func TestScriptDirStaysInTheWorktree(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	writeConfig(t, filepath.Join(project.Root, config.Path), `{"version": 1, "scripts": {"where": {"command": ["git", "status"], "dir": "sub"}}}`)
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	var scripts RepoScripts
	must(t, call(t, dir, "script.list", repoParams{Repo: project.ID}, &scripts))
	must(t, call(t, dir, "script.trust", scriptTrustParams{Repo: project.ID, Digest: scripts.Digest}, nil))
	if err := os.Symlink(t.TempDir(), filepath.Join(task.Workspace.Path, "sub")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if _, err := runScript(t, dir, scriptRunParams{Task: task.ID, Name: "where"}); errCode(err) != "script_failed" || !strings.Contains(err.Error(), "outside the worktree") {
		t.Fatalf("escaping dir: %v", err)
	}
}

// TestScriptDirIsTheRealPath: a script's directory reached through a link
// inside the worktree runs in the link's real target, so swapping the link
// after the check cannot redirect it.
func TestScriptDirIsTheRealPath(t *testing.T) {
	wt := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(wt, "real", "deep"), 0o755))
	if err := os.Symlink("real", filepath.Join(wt, "link")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(wt, "real", "deep"))
	must(t, err)
	got, err := scriptDir(wt, filepath.Join("link", "deep"))
	if err != nil || got != want {
		t.Fatalf("scriptDir = %q, %v; want %q", got, err, want)
	}
	if got, err := scriptDir(wt, ""); err != nil || got != wt {
		t.Fatalf("no dir: %q, %v", got, err)
	}
}

// TestScriptDirRefusesJunctionsOut: as TestScriptDirStaysInTheWorktree, for
// a Windows junction, which filepath.EvalSymlinks does not follow.
func TestScriptDirRefusesJunctionsOut(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	writeConfig(t, filepath.Join(project.Root, config.Path), `{"version": 1, "scripts": {"where": {"command": ["git", "status"], "dir": "sub"}}}`)
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	var scripts RepoScripts
	must(t, call(t, dir, "script.list", repoParams{Repo: project.ID}, &scripts))
	must(t, call(t, dir, "script.trust", scriptTrustParams{Repo: project.ID, Digest: scripts.Digest}, nil))
	junction(t, filepath.Join(task.Workspace.Path, "sub"), t.TempDir())
	if _, err := runScript(t, dir, scriptRunParams{Task: task.ID, Name: "where"}); errCode(err) != "script_failed" || !strings.Contains(err.Error(), "outside the worktree") {
		t.Fatalf("junction dir: %v", err)
	}
}

// A setup that fails without output ends its error at the next step, not
// with an empty excerpt.
func TestSilentScriptFailureHasNoEmptyExcerpt(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	project := addProject(t, dir, newRepo(t, ""))
	var c RepoConfig
	must(t, call(t, dir, "config.show", repoParams{Repo: project}, &c))
	writeConfig(t, c.SharedPath, `{"version": 1, "scripts": {"setup": {"command": ["git", "rev-parse", "--verify", "--quiet", "refs/heads/nope"]}}}`)
	var scripts RepoScripts
	must(t, call(t, dir, "script.list", repoParams{Repo: project}, &scripts))
	must(t, call(t, dir, "script.trust", scriptTrustParams{Repo: project, Digest: scripts.Digest}, nil))
	task := newTaskIn(t, dir, project, "Fix")
	err := call(t, dir, "task.start", taskStartParams{ID: task.ID}, nil)
	if errCode(err) != "script_failed" || !strings.HasSuffix(err.Error(), fmt.Sprintf("run `narby run %d setup`", task.ID)) {
		t.Fatalf("silent failure: %q", err)
	}
}
