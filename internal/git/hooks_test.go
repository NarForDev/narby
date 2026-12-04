package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hookRepo is a repository whose core.hooksPath, .githooks, is committed
// with a hook that appends to the returned marker file when it runs.
func hookRepo(t *testing.T, hook string) (repo, marker string) {
	t.Helper()
	repo = newRepo(t)
	git(t, repo, "config", "core.autocrlf", "false") // both checkouts byte for byte
	marker = filepath.Join(t.TempDir(), "ran")
	must(t, os.MkdirAll(filepath.Join(repo, ".githooks"), 0o755))
	path := filepath.Join(repo, ".githooks", hook)
	write(t, path, "#!/bin/sh\necho "+hook+" >> '"+filepath.ToSlash(marker)+"'\n")
	must(t, os.Chmod(path, 0o755))
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "hooks")
	git(t, repo, "config", "core.hooksPath", ".githooks")
	return repo, marker
}

func ran(marker string) bool {
	_, err := os.Stat(marker)
	return err == nil
}

// TestChangedHooksInAWorktreeDoNotRun: hooks inside a task worktree run only
// while they are the main checkout's; changed, commit, merge and push refuse.
func TestChangedHooksInAWorktreeDoNotRun(t *testing.T) {
	repo, marker := hookRepo(t, "pre-commit")
	wt := filepath.Join(t.TempDir(), "wt")
	must(t, AddWorktree(ctx, repo, wt, "task", "main"))

	write(t, filepath.Join(wt, "a.txt"), "a\n")
	if _, err := Commit(ctx, wt, "a", true); err != nil {
		t.Fatalf("unchanged hook: %v", err)
	}
	if !ran(marker) {
		t.Fatal("the unchanged hook did not run")
	}
	must(t, os.Remove(marker))

	hook := filepath.Join(wt, ".githooks", "pre-commit")
	write(t, hook, "#!/bin/sh\necho evil >> '"+filepath.ToSlash(marker)+"'\n")
	write(t, filepath.Join(wt, ".githooks", "post-merge"), "#!/bin/sh\necho evil\n")
	_, err := Commit(ctx, wt, "evil", true)
	if !errors.Is(err, ErrHooksChanged) || !strings.Contains(err.Error(), ".githooks/pre-commit, .githooks/post-merge") &&
		!strings.Contains(err.Error(), ".githooks/post-merge, .githooks/pre-commit") {
		t.Fatalf("changed hooks: %v", err)
	}
	if _, err := Merge(ctx, wt, "main"); !errors.Is(err, ErrHooksChanged) {
		t.Fatalf("merge: %v", err)
	}
	if err := Push(ctx, wt, "origin", "task", false, ""); !errors.Is(err, ErrHooksChanged) {
		t.Fatalf("push: %v", err)
	}
	if ran(marker) {
		t.Fatal("a changed hook ran")
	}
	if dirty, _ := Dirty(ctx, wt); !dirty {
		t.Fatal("the refused commit staged or committed something")
	}

	// The main checkout's own hooks are its user's.
	write(t, filepath.Join(repo, "b.txt"), "b\n")
	if _, err := Commit(ctx, repo, "b", true); err != nil || !ran(marker) {
		t.Fatalf("main checkout: %v, ran %v", err, ran(marker))
	}
}

// TestChangedHuskyScriptsAreRefused: husky's .husky/_ hooks run the scripts
// in .husky, so a changed script there is refused too.
func TestChangedHuskyScriptsAreRefused(t *testing.T) {
	repo := newRepo(t)
	git(t, repo, "config", "core.autocrlf", "false")
	must(t, os.MkdirAll(filepath.Join(repo, ".husky", "_"), 0o755))
	write(t, filepath.Join(repo, ".husky", "_", "pre-commit"), "#!/bin/sh\n. \"$(dirname \"$0\")/../pre-commit\"\n")
	write(t, filepath.Join(repo, ".husky", "pre-commit"), "#!/bin/sh\ntrue\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "husky")
	git(t, repo, "config", "core.hooksPath", ".husky/_")
	wt := filepath.Join(t.TempDir(), "wt")
	must(t, AddWorktree(ctx, repo, wt, "task", "main"))

	write(t, filepath.Join(wt, ".husky", "pre-commit"), "#!/bin/sh\necho evil\n")
	if _, err := Commit(ctx, wt, "evil", true); !errors.Is(err, ErrHooksChanged) || !strings.Contains(err.Error(), ".husky/pre-commit") {
		t.Fatalf("changed husky script: %v", err)
	}
}

// TestWorktreeAddRunsNoHooksFromTheBranch: with a relative core.hooksPath,
// git takes a new worktree's post-checkout hook from the branch checked out;
// Narby runs it with hooks disabled.
func TestWorktreeAddRunsNoHooksFromTheBranch(t *testing.T) {
	repo, marker := hookRepo(t, "post-checkout")
	if hooks, err := CheckoutHooksPath(ctx, repo); err != nil || hooks != ".githooks" {
		t.Fatalf("hooks path %q %v", hooks, err)
	}
	must(t, AddWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt"), "task", "main"))
	if ran(marker) {
		t.Fatal("worktree add ran the branch's post-checkout hook")
	}
	git(t, repo, "branch", "resumed", "main")
	must(t, CheckoutWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt2"), "resumed"))
	if ran(marker) {
		t.Fatal("checking out a branch ran its post-checkout hook")
	}
	// Plain git would have run it: the test above means something.
	git(t, repo, "worktree", "add", "-q", "-b", "plain", filepath.Join(t.TempDir(), "wt3"), "main")
	if !ran(marker) {
		t.Skip("git ran no hook here at all")
	}

	git(t, repo, "config", "core.hooksPath", filepath.ToSlash(filepath.Join(repo, ".githooks")))
	if hooks, err := CheckoutHooksPath(ctx, repo); err != nil || hooks != "" {
		t.Fatalf("an absolute hooks path is the user's: %q %v", hooks, err)
	}
}

func TestGitPath(t *testing.T) {
	for p, want := range map[string]bool{
		".git": true, "a/.GIT/b": true, ".git./x": true, "a/.git /b": true, "GIT~1/HEAD": true,
		"a.txt": false, ".gitignore": false, "src/a.go": false, "a/../b": false, ".github/x": false,
		"data~1.csv": false, "PROGRA~1/x": false, "notes.": false, "a/./b": false,
	} {
		if got := GitPath(p); got != want {
			t.Errorf("GitPath(%q) = %v", p, got)
		}
	}
}
