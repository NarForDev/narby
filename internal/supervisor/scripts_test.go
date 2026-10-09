package supervisor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/suki/internal/config"
	"github.com/NarForDev/suki/internal/git"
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
	if err := call(t, dir, "task.start", taskStartParams{ID: task.ID}, nil); errCode(err) != "untrusted" || !strings.Contains(err.Error(), "suki scripts trust") {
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
