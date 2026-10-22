package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/NarForDev/suki/internal/git"
)

// copyRepo is a repository with a tracked file and the untracked files a
// project keeps out of git.
func copyRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	write := func(name, content string, perm os.FileMode) {
		path := filepath.Join(repo, filepath.FromSlash(name))
		must(t, os.MkdirAll(filepath.Dir(path), 0o755))
		must(t, os.WriteFile(path, []byte(content), perm))
	}
	write(".gitignore", ".env*\nconfig/*.local.yml\n", 0o644)
	write("config/app.yml", "tracked: true\n", 0o644)
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-q", "-m", "initial"},
	} {
		_, err := git.Run(ctx, repo, git.DefaultTimeout, args...)
		must(t, err)
	}
	write(".env", "TOKEN=secret\n", 0o600)
	write(".env.local", "PORT=3000\n", 0o644)
	write("config/app.local.yml", "debug: true\n", 0o644)
	must(t, os.MkdirAll(filepath.Join(repo, "config", "dir.local.yml"), 0o755)) // a directory a glob finds
	return repo
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func paths(files []CopyFile) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func TestPlanCopyFindsUntrackedFiles(t *testing.T) {
	repo := copyRepo(t)
	plan, err := PlanCopy(ctx, repo, []string{".*", "config/*.yml", "config/*.local.yml", ".env.test"})
	must(t, err)
	if got, want := paths(plan.Files), []string{".env", ".env.local", "config/app.local.yml"}; !slices.Equal(got, want) {
		t.Fatalf("files %v, want %v", got, want)
	}
	skipped := map[string]string{}
	for _, s := range plan.Skipped {
		skipped[s.Path] = s.Reason
	}
	want := map[string]string{
		".git":                 "in .git",
		".gitignore":           "tracked by git, so the worktree has it",
		"config/app.yml":       "tracked by git, so the worktree has it",
		"config/dir.local.yml": "a directory; list the files in it",
	}
	if len(skipped) != len(want) {
		t.Fatalf("skipped %v, want %v", skipped, want)
	}
	for p, reason := range want {
		if skipped[p] != reason {
			t.Errorf("%s: skipped %q, want %q", p, skipped[p], reason)
		}
	}
	if !slices.Equal(plan.Missing, []string{".env.test"}) {
		t.Errorf("missing %v", plan.Missing)
	}
	if f := plan.Files[0]; f.Size != int64(len("TOKEN=secret\n")) || runtime.GOOS != "windows" && f.Mode != 0o600 {
		t.Errorf(".env: %+v", f)
	}
}

func TestPlanCopySkipsLinks(t *testing.T) {
	repo := copyRepo(t)
	outside := filepath.Join(t.TempDir(), "id_rsa")
	must(t, os.WriteFile(outside, []byte("key"), 0o600))
	if err := os.Symlink(outside, filepath.Join(repo, ".env.key")); err != nil {
		t.Skipf("cannot create symbolic links here: %v", err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(repo, "ssh")); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanCopy(ctx, repo, []string{".env.key", "ssh/id_rsa"})
	must(t, err)
	if len(plan.Files) != 0 {
		t.Fatalf("copied through a link: %v", paths(plan.Files))
	}
	want := []CopySkip{{".env.key", "a symbolic link"}, {"ssh/id_rsa", "leads outside the repository"}}
	if !slices.Equal(plan.Skipped, want) || len(plan.Missing) != 0 {
		t.Fatalf("plan: %+v", plan)
	}
	// A glob finds links by name, and skips them too.
	plan, err = PlanCopy(ctx, repo, []string{".env.k*"})
	must(t, err)
	if len(plan.Files) != 0 || !slices.Equal(plan.Skipped, want[:1]) {
		t.Fatalf("glob plan: %+v", plan)
	}
}

func TestApplyCopyKeepsWhatTheWorktreeHas(t *testing.T) {
	repo := copyRepo(t)
	plan, err := PlanCopy(ctx, repo, []string{".env", ".env.local", "config/*.local.yml"})
	must(t, err)
	worktree := t.TempDir()
	must(t, os.WriteFile(filepath.Join(worktree, ".env.local"), []byte("PORT=4000\n"), 0o644))

	result, err := ApplyCopy(repo, worktree, plan.Files, false)
	must(t, err)
	if !slices.Equal(result.Copied, []string{".env", "config/app.local.yml"}) || !slices.Equal(result.Existing, []string{".env.local"}) {
		t.Fatalf("result %+v", result)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(worktree, filepath.FromSlash(name)))
		must(t, err)
		return string(data)
	}
	if read(".env") != "TOKEN=secret\n" || read("config/app.local.yml") != "debug: true\n" || read(".env.local") != "PORT=4000\n" {
		t.Fatal("contents")
	}
	if info, err := os.Stat(filepath.Join(worktree, ".env")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf(".env mode: %v %v", info, err)
	}
	if got := result.Summary(); got != "copied 2 files (.env, config/app.local.yml) into the worktree; the agent can read them; kept 1 file the worktree has already (.env.local)" {
		t.Errorf("summary %q", got)
	}

	// Forced, a file is replaced, but a directory in its place is kept.
	must(t, os.Remove(filepath.Join(worktree, ".env")))
	must(t, os.Mkdir(filepath.Join(worktree, ".env"), 0o755))
	result, err = ApplyCopy(repo, worktree, plan.Files, true)
	must(t, err)
	if !slices.Equal(result.Copied, []string{".env.local", "config/app.local.yml"}) || !slices.Equal(result.Existing, []string{".env"}) {
		t.Fatalf("forced %+v", result)
	}
	if read(".env.local") != "PORT=3000\n" {
		t.Fatal("not replaced")
	}
	if got := (CopyResult{}).Summary(); got != "copied no files: none of the listed files exist" {
		t.Errorf("empty summary %q", got)
	}
}
