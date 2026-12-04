package supervisor

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/workspace"
)

// The setup script hashes .env, so it passes only if .env was copied first.
const copyConfig = `{"version": 1, "copy": [".env", ".env.test"], "scripts": {
	"setup": {"command": ["git", "hash-object", ".env"]}}}`

func TestCopyFilesIntoWorktrees(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var c RepoConfig
	must(t, call(t, dir, "config.show", repoParams{Repo: project.ID}, &c))
	writeConfig(t, c.SharedPath, copyConfig)
	env := filepath.Join(project.Root, ".env")
	must(t, os.WriteFile(env, []byte("TOKEN=one\n"), 0o600))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))

	var preview CopyPreview
	must(t, call(t, dir, "copy.preview", repoParams{Repo: project.ID}, &preview))
	if preview.Trusted || !slices.Equal(preview.Patterns, []string{".env", ".env.test"}) || len(preview.Files) != 1 ||
		preview.Files[0].Path != ".env" || !slices.Equal(preview.Missing, []string{".env.test"}) {
		t.Fatalf("preview: %+v", preview)
	}
	// The list arrives with the repository: nothing is copied, and no
	// worktree created, until it is trusted.
	if err := call(t, dir, "task.start", taskStartParams{ID: task.ID}, nil); errCode(err) != "untrusted" || !strings.Contains(err.Error(), "files to copy") {
		t.Fatalf("untrusted start: %v", err)
	}
	var scripts RepoScripts
	must(t, call(t, dir, "script.list", repoParams{Repo: project.ID}, &scripts))
	if !slices.Equal(scripts.Copy, []string{".env", ".env.test"}) {
		t.Fatalf("scripts list: %+v", scripts)
	}
	must(t, call(t, dir, "script.trust", scriptTrustParams{Repo: project.ID, Digest: scripts.Digest}, nil))

	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task)) // setup passed: .env was there
	if task.Copied == nil || !slices.Equal(task.Copied.Copied, []string{".env"}) {
		t.Fatalf("start copied %+v", task.Copied)
	}
	copied := filepath.Join(task.Workspace.Path, ".env")
	if data, err := os.ReadFile(copied); err != nil || string(data) != "TOKEN=one\n" {
		t.Fatalf("copied .env: %q %v", data, err)
	}

	// Copying again keeps the worktree's file, unless forced.
	must(t, os.WriteFile(env, []byte("TOKEN=two\n"), 0o600))
	var result workspace.CopyResult
	must(t, call(t, dir, "copy.run", copyRunParams{Task: task.ID}, &result))
	if !slices.Equal(result.Existing, []string{".env"}) || len(result.Copied) != 0 {
		t.Fatalf("copy again: %+v", result)
	}
	must(t, call(t, dir, "copy.run", copyRunParams{Task: task.ID, Force: true}, &result))
	if data, _ := os.ReadFile(copied); string(data) != "TOKEN=two\n" || !slices.Equal(result.Copied, []string{".env"}) {
		t.Fatalf("forced copy: %q %+v", data, result)
	}

	// A changed list needs trusting again.
	writeConfig(t, c.SharedPath, strings.Replace(copyConfig, `".env.test"`, `".env.prod"`, 1))
	if err := call(t, dir, "copy.run", copyRunParams{Task: task.ID}, nil); errCode(err) != "untrusted" {
		t.Fatalf("changed list: %v", err)
	}
	// A repository that copies nothing says how to list files.
	writeConfig(t, c.SharedPath, `{"version": 1}`)
	if err := call(t, dir, "copy.run", copyRunParams{Task: task.ID}, nil); errCode(err) != "conflict" || !strings.Contains(err.Error(), `"copy"`) {
		t.Fatalf("nothing to copy: %v", err)
	}
}

// Without a copy list, a start reports nothing copied.
func TestStartWithoutCopyListCopiesNothing(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	must(t, os.WriteFile(filepath.Join(project.Root, ".env"), []byte("x"), 0o600))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	if task.Copied != nil || !missing(filepath.Join(task.Workspace.Path, ".env")) {
		t.Fatalf("copied without a list: %+v", task.Copied)
	}
}

// A copy that fails partway says what was copied, what was not, and what
// to run next; setup does not run. Unchanged copies do not stop removal.
func TestCopyFailureSaysWhatToRunNext(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	// On branch "other", cfg is a file, so cfg/local.env cannot be copied there.
	gitIn(t, repo, "checkout", "-q", "-b", "other")
	commitFile(t, repo, "cfg", "a file\n", "cfg is a file")
	gitIn(t, repo, "checkout", "-q", "main")
	must(t, os.MkdirAll(filepath.Join(repo, "cfg"), 0o755))
	must(t, os.WriteFile(filepath.Join(repo, "cfg", "local.env"), []byte("A=1\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(repo, ".env"), []byte("B=2\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("*.env\n"), 0o600))
	project := addProject(t, dir, repo)
	var c RepoConfig
	must(t, call(t, dir, "config.show", repoParams{Repo: project}, &c))
	writeConfig(t, c.SharedPath, `{"version": 1, "copy": [".env", "cfg/local.env"], "scripts": {"setup": {"command": ["git", "tag", "setup-ran"]}}}`)
	var scripts RepoScripts
	must(t, call(t, dir, "script.list", repoParams{Repo: project}, &scripts))
	must(t, call(t, dir, "script.trust", scriptTrustParams{Repo: project, Digest: scripts.Digest}, nil))

	task := newTaskIn(t, dir, project, "Fix")
	err := call(t, dir, "task.start", taskStartParams{ID: task.ID, Base: "other"}, nil)
	for _, want := range []string{"copied .env; could not copy 1 file: cfg/local.env (", "setup did not run",
		fmt.Sprintf("run `narby copy %d` and `narby run %d setup`", task.ID, task.ID)} {
		if errCode(err) != "copy_failed" || !strings.Contains(err.Error(), want) {
			t.Fatalf("start: want %q in %v", want, err)
		}
	}
	if got := tags(t, repo); got != "" {
		t.Fatalf("setup ran after a failed copy: tags %q", got)
	}
	err = call(t, dir, "copy.run", copyRunParams{Task: task.ID}, nil)
	if errCode(err) != "copy_failed" || strings.Contains(err.Error(), "worktree is ready") ||
		!strings.Contains(err.Error(), fmt.Sprintf("fix it and run `narby copy %d` again", task.ID)) {
		t.Fatalf("copy again: %v", err)
	}

	// From main, both files copy; unchanged, they do not block removal.
	other := newTaskIn(t, dir, project, "Other")
	must(t, call(t, dir, "task.start", taskStartParams{ID: other.ID}, &other))
	if other.Copied == nil || len(other.Copied.Copied) != 2 {
		t.Fatalf("copied %+v", other.Copied)
	}
	must(t, call(t, dir, "workspace.remove", workspaceRemoveParams{ID: other.ID}, nil))
}
