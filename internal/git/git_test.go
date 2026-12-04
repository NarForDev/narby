package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

// newRepo creates a temporary repository with one commit on main.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"commit", "-q", "--allow-empty", "-m", "initial"},
	} {
		if _, err := Run(ctx, dir, DefaultTimeout, args...); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// samePath compares paths as git reports them: with symlinks (macOS /var)
// and Windows short names (RUNNER~1) resolved.
func samePath(a, b string) bool {
	return strings.EqualFold(resolved(a), resolved(b))
}

func resolved(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

// TestCommandsRunNoFsmonitor: a core.fsmonitor program planted in a
// repository's or worktree's config is not run by Narby's own git commands,
// such as the status behind Dirty and Ignored.
func TestCommandsRunNoFsmonitor(t *testing.T) {
	repo := newRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(ctx, repo, wt, "task", "main"); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "monitor.sh")
	write(t, script, "#!/bin/sh\necho ran > '"+filepath.ToSlash(marker)+"'\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "config", "core.fsmonitor", filepath.ToSlash(script))
	for _, dir := range []string{repo, wt} {
		write(t, filepath.Join(dir, "new.txt"), "x\n")
		if dirty, err := Dirty(ctx, dir); err != nil || !dirty {
			t.Fatalf("dirty %s: %v %v", dir, dirty, err)
		}
		if _, err := Ignored(ctx, dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("the planted fsmonitor program ran")
	}
}

func TestTopLevelFromSubdirectory(t *testing.T) {
	repo := newRepo(t)
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	top, err := TopLevel(ctx, sub)
	if err != nil || !samePath(top, repo) {
		t.Fatalf("top=%q err=%v want %q", top, err, repo)
	}
	if _, err := TopLevel(ctx, t.TempDir()); err == nil {
		t.Fatal("non-repository accepted")
	}
}

func TestResolveCommitRejectsOptionLikeRefs(t *testing.T) {
	repo := newRepo(t)
	head, err := ResolveCommit(ctx, repo, "HEAD")
	if err != nil || len(head) != 40 {
		t.Fatalf("head=%q err=%v", head, err)
	}
	if _, err := ResolveCommit(ctx, repo, "--output=x"); err == nil {
		t.Fatal("option-like ref resolved")
	}
	if _, err := os.Stat(filepath.Join(repo, "x")); !os.IsNotExist(err) {
		t.Fatal("option-like ref was interpreted as an option")
	}
}

func TestWorktreeLifecycle(t *testing.T) {
	repo := newRepo(t)
	head, _ := ResolveCommit(ctx, repo, "HEAD")
	path := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(ctx, repo, path, "narby/1-x", head); err != nil {
		t.Fatal(err)
	}
	if commit, ok, err := BranchCommit(ctx, repo, "narby/1-x"); err != nil || !ok || commit != head {
		t.Fatalf("branch: %q %v %v", commit, ok, err)
	}
	list, err := Worktrees(ctx, repo)
	if err != nil || len(list) != 2 || !samePath(list[1].Path, path) || list[1].Head != head || list[1].Branch != "narby/1-x" {
		t.Fatalf("worktrees: %+v %v", list, err)
	}
	if err := os.WriteFile(filepath.Join(path, "new.txt"), []byte("work"), 0o600); err != nil {
		t.Fatal(err)
	}
	if dirty, err := Dirty(ctx, path); err != nil || !dirty {
		t.Fatalf("untracked file not dirty: %v %v", dirty, err)
	}
	if err := RemoveWorktree(ctx, repo, path, false); err == nil {
		t.Fatal("removed a worktree with untracked work")
	}
	if err := RemoveWorktree(ctx, repo, path, true); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := BranchCommit(ctx, repo, "narby/1-x"); !ok {
		t.Fatal("removing the worktree deleted its branch")
	}
	if err := CheckoutWorktree(ctx, repo, path, "narby/1-x"); err != nil {
		t.Fatalf("existing branch not checked out again: %v", err)
	}
	if _, ok, err := BranchCommit(ctx, repo, "missing"); ok || err != nil {
		t.Fatalf("missing branch reported: %v %v", ok, err)
	}
}

func TestTimeoutKillsGitAndItsChildren(t *testing.T) {
	repo := newRepo(t)
	started := time.Now()
	_, err := Run(ctx, repo, 300*time.Millisecond, "-c", "alias.slow=!sleep 30", "slow")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err=%v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("timeout took %v; a child kept the command alive", elapsed)
	}
}

func TestFailureReportsGitMessage(t *testing.T) {
	_, err := Run(ctx, newRepo(t), DefaultTimeout, "checkout", "no-such-branch")
	if err == nil || !strings.Contains(err.Error(), "no-such-branch") {
		t.Fatalf("err=%v", err)
	}
}
