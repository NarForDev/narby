package git

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := Run(ctx, dir, DefaultTimeout, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func TestWorktreeStatusSeparatesStagedUnstagedAndUntracked(t *testing.T) {
	repo := newRepo(t)
	write(t, filepath.Join(repo, "a.txt"), "a\n")
	write(t, filepath.Join(repo, "b.txt"), "b\n")
	gitT(t, repo, "add", "a.txt", "b.txt")
	gitT(t, repo, "commit", "-q", "-m", "files")
	write(t, filepath.Join(repo, "a.txt"), "changed\n")    // unstaged
	write(t, filepath.Join(repo, "new file.txt"), "new\n") // untracked, with a space
	gitT(t, repo, "mv", "b.txt", "renamed.txt")            // staged rename
	st, err := WorktreeStatus(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if st.Branch != "main" || len(st.Head) != 40 || st.Operation != "" {
		t.Fatalf("branch %q head %q operation %q", st.Branch, st.Head, st.Operation)
	}
	if want := []Change{{Path: "renamed.txt", Status: "R"}}; !reflect.DeepEqual(st.Staged, want) {
		t.Errorf("staged = %+v, want %+v", st.Staged, want)
	}
	if want := []Change{{Path: "a.txt", Status: "M"}}; !reflect.DeepEqual(st.Unstaged, want) {
		t.Errorf("unstaged = %+v, want %+v", st.Unstaged, want)
	}
	if want := []string{"new file.txt"}; !reflect.DeepEqual(st.Untracked, want) {
		t.Errorf("untracked = %v, want %v", st.Untracked, want)
	}
	if st.Clean() {
		t.Error("a changed worktree reported clean")
	}
}

func TestCommitReadsTheMessageFromStdinAndCanStageEverything(t *testing.T) {
	repo := newRepo(t)
	write(t, filepath.Join(repo, "a.txt"), "a\n")
	message := "--amend looks like an option\n\nbody line"
	commit, err := Commit(ctx, repo, message, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := gitT(t, repo, "log", "-1", "--format=%B", commit); got != strings.TrimSpace(message) {
		t.Errorf("message = %q", got)
	}
	if got := gitT(t, repo, "rev-list", "--count", "HEAD"); got != "2" {
		t.Errorf("commits = %s, want 2 (no amend)", got)
	}
	if st, err := WorktreeStatus(ctx, repo); err != nil || !st.Clean() {
		t.Fatalf("after commit --all: %+v, %v", st, err)
	}
}

// newOrigin gives repo a bare repository as its origin and pushes main.
func newOrigin(t *testing.T, repo string) string {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitT(t, repo, "init", "-q", "--bare", bare)
	gitT(t, repo, "remote", "add", "origin", bare)
	return bare
}

func TestPushForcesOnlyWithLease(t *testing.T) {
	repo := newRepo(t)
	bare := newOrigin(t, repo)
	if err := Push(ctx, repo, "origin", "main", false, ""); err != nil {
		t.Fatal(err)
	}
	pushed := gitT(t, bare, "rev-parse", "refs/heads/main")
	if pushed != gitT(t, repo, "rev-parse", "HEAD") {
		t.Fatal("main was not pushed")
	}
	tracking, ok, err := RefCommit(ctx, repo, "refs/remotes/origin/main")
	if err != nil || !ok || tracking != pushed {
		t.Fatalf("remote-tracking ref = %q %v %v", tracking, ok, err)
	}

	// Someone else pushes to the remote; the local tracking ref is stale.
	other := filepath.Join(t.TempDir(), "other")
	gitT(t, repo, "clone", "-q", "-b", "main", bare, other)
	gitT(t, other, "-c", "user.email=o@example.com", "-c", "user.name=O", "commit", "-q", "--allow-empty", "-m", "theirs")
	gitT(t, other, "push", "-q", "origin", "main")
	theirs := gitT(t, other, "rev-parse", "HEAD")

	gitT(t, repo, "commit", "-q", "--amend", "--allow-empty", "-m", "rewritten")
	if err := Push(ctx, repo, "origin", "main", false, ""); err == nil {
		t.Fatal("a non-fast-forward push succeeded without force")
	}
	// The lease is the stale tracking commit, so even a forced push refuses
	// to overwrite the commit it has not seen.
	if err := Push(ctx, repo, "origin", "main", true, tracking); err == nil {
		t.Fatal("force-with-lease overwrote a commit it had not seen")
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/main"); got != theirs {
		t.Fatalf("remote main = %s, want their %s", got, theirs)
	}
	// With the lease matching the remote, the forced push goes through.
	if err := Push(ctx, repo, "origin", "main", true, theirs); err != nil {
		t.Fatal(err)
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/main"); got != gitT(t, repo, "rev-parse", "HEAD") {
		t.Fatal("forced push with a matching lease did not update the remote")
	}
}

func TestPushRefusesAnOptionLikeRemote(t *testing.T) {
	repo := newRepo(t)
	if err := Push(ctx, repo, "--receive-pack=touch pwned", "main", false, ""); err == nil {
		t.Fatal("an option-like remote was accepted")
	}
	if _, err := os.Stat(filepath.Join(repo, "pwned")); err == nil {
		t.Fatal("an option-like remote ran a program")
	}
}

func TestMergeFastForwardsMergesAndAbortsOnConflict(t *testing.T) {
	repo := newRepo(t)
	gitT(t, repo, "branch", "task")
	write(t, filepath.Join(repo, "base.txt"), "base\n")
	gitT(t, repo, "add", "base.txt")
	gitT(t, repo, "commit", "-q", "-m", "base change")
	main := gitT(t, repo, "rev-parse", "HEAD")
	gitT(t, repo, "checkout", "-q", "task")

	head, err := Merge(ctx, repo, "main")
	if err != nil || head != main {
		t.Fatalf("fast-forward: %s, %v; want %s", head, err, main)
	}

	// Diverge on the same line in both branches.
	write(t, filepath.Join(repo, "base.txt"), "task\n")
	gitT(t, repo, "commit", "-q", "-am", "task change")
	before := gitT(t, repo, "rev-parse", "HEAD")
	gitT(t, repo, "checkout", "-q", "main")
	write(t, filepath.Join(repo, "base.txt"), "main\n")
	gitT(t, repo, "commit", "-q", "-am", "main change")
	gitT(t, repo, "checkout", "-q", "task")

	_, err = Merge(ctx, repo, "main")
	var conflict *MergeConflictError
	if !errors.As(err, &conflict) || !reflect.DeepEqual(conflict.Files, []string{"base.txt"}) {
		t.Fatalf("conflicting merge: %v", err)
	}
	st, err := WorktreeStatus(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if st.Operation != "" || !st.Clean() || st.Head != before {
		t.Fatalf("after a conflict the worktree is not as before: %+v", st)
	}

	if _, err := Merge(ctx, repo, "--upload-pack=x"); err == nil {
		t.Fatal("an option-like ref was merged")
	}
}

func TestFullRefNameRecognisesBranchesOnly(t *testing.T) {
	repo := newRepo(t)
	head := gitT(t, repo, "rev-parse", "HEAD")
	gitT(t, repo, "tag", "v1")
	for ref, want := range map[string]string{"HEAD": "refs/heads/main", "main": "refs/heads/main", head: "", "v1": ""} {
		if got, err := FullRefName(ctx, repo, ref); err != nil || got != want {
			t.Errorf("FullRefName(%s) = %q, %v; want %q", ref, got, err, want)
		}
	}
	for name, want := range map[string]bool{"feature/x": true, "-x": false, "a..b": false, "": false} {
		if got := ValidBranchName(ctx, repo, name); got != want {
			t.Errorf("ValidBranchName(%q) = %v", name, got)
		}
	}
}
