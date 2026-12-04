package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/git"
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
	if got := (CopyResult{}).Summary(); got != "copied no files: the list finds no untracked files to copy in the repository's checkout" {
		t.Errorf("empty summary %q", got)
	}
}

// A forced copy replaces a read-only file and does not write through a hard
// link; a file that fails is reported and the others are still copied.
func TestApplyCopyForcedReplacesAndContinues(t *testing.T) {
	repo := copyRepo(t)
	plan, err := PlanCopy(ctx, repo, []string{".env", ".env.local", "config/*.local.yml"})
	must(t, err)
	worktree := t.TempDir()
	_, err = ApplyCopy(repo, worktree, plan.Files, false)
	must(t, err)
	wtEnv := filepath.Join(worktree, ".env")
	must(t, os.Chmod(wtEnv, 0o400))
	outside := filepath.Join(t.TempDir(), "outside")
	must(t, os.WriteFile(outside, []byte("OUTSIDE\n"), 0o644))
	must(t, os.Remove(filepath.Join(worktree, "config", "app.local.yml")))
	must(t, os.Link(outside, filepath.Join(worktree, "config", "app.local.yml")))
	must(t, os.WriteFile(filepath.Join(repo, ".env"), []byte("TOKEN=new\n"), 0o600))
	must(t, os.Remove(filepath.Join(repo, ".env.local"))) // gone since the plan

	result, err := ApplyCopy(repo, worktree, plan.Files, true)
	if err == nil || !strings.Contains(err.Error(), "could not copy 1 file: .env.local (") {
		t.Fatalf("error %v", err)
	}
	if !slices.Equal(result.Copied, []string{".env", "config/app.local.yml"}) || len(result.Failed) != 1 || result.Failed[0].Path != ".env.local" {
		t.Fatalf("result %+v", result)
	}
	if data, _ := os.ReadFile(wtEnv); string(data) != "TOKEN=new\n" {
		t.Fatalf("read-only .env not replaced: %q", data)
	}
	if data, _ := os.ReadFile(outside); string(data) != "OUTSIDE\n" {
		t.Fatalf("wrote through a hard link: %q", data)
	}
	if !strings.HasSuffix(result.Summary(), "could not copy 1 file (.env.local)") {
		t.Errorf("summary %q", result.Summary())
	}
	entries, _ := os.ReadDir(worktree)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".narby-") {
			t.Errorf("left a temporary file: %s", e.Name())
		}
	}
}

// A file that grew past the limit since the plan fails rather than being cut.
func TestApplyCopyRefusesAFileThatGrew(t *testing.T) {
	if testing.Short() {
		t.Skip("writes a 64 MB file")
	}
	repo := copyRepo(t)
	plan, err := PlanCopy(ctx, repo, []string{".env"})
	must(t, err)
	must(t, os.WriteFile(filepath.Join(repo, ".env"), make([]byte, MaxCopySize+1), 0o600))
	worktree := t.TempDir()
	result, err := ApplyCopy(repo, worktree, plan.Files, false)
	if err == nil || len(result.Copied) != 0 || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("copied a grown file: %+v %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(worktree, ".env")); !os.IsNotExist(err) {
		t.Fatalf("left a partial file: %v", err)
	}
}

// A plain path typed in another case finds the file by its real name, so a
// tracked file is known to be tracked on a case-insensitive file system.
func TestPlanCopyUsesNamesAsOnDisk(t *testing.T) {
	repo := copyRepo(t)
	if _, err := os.Stat(filepath.Join(repo, "CONFIG", "APP.YML")); err != nil {
		t.Skip("case-sensitive file system")
	}
	plan, err := PlanCopy(ctx, repo, []string{"CONFIG/APP.YML", ".ENV"})
	must(t, err)
	if !slices.Equal(paths(plan.Files), []string{".env"}) {
		t.Fatalf("files %v", paths(plan.Files))
	}
	if !slices.Equal(plan.Skipped, []CopySkip{{"config/app.yml", "tracked by git, so the worktree has it"}}) {
		t.Fatalf("skipped %+v", plan.Skipped)
	}
}

// Files in a .git directory anywhere, or under a name that may stand for
// one, are skipped; too many files is an error.
func TestPlanCopySkipsGitDirsAndLimitsFiles(t *testing.T) {
	repo := copyRepo(t)
	for _, name := range []string{"sub/.git/x", "sub/git~9/x", "sub/ok/x"} {
		must(t, os.MkdirAll(filepath.Join(repo, filepath.Dir(name)), 0o755))
		must(t, os.WriteFile(filepath.Join(repo, filepath.FromSlash(name)), []byte("x"), 0o644))
	}
	plan, err := PlanCopy(ctx, repo, []string{"sub/*/x"})
	must(t, err)
	if !slices.Equal(paths(plan.Files), []string{"sub/ok/x"}) {
		t.Fatalf("files %v", paths(plan.Files))
	}
	if !slices.Equal(plan.Skipped, []CopySkip{{"sub/.git/x", "in .git"}, {"sub/git~9/x", "in .git"}}) {
		t.Fatalf("skipped %+v", plan.Skipped)
	}

	many := filepath.Join(repo, "many")
	must(t, os.Mkdir(many, 0o755))
	for i := range maxCopyFiles + 1 {
		must(t, os.WriteFile(filepath.Join(many, fmt.Sprintf("f%d", i)), nil, 0o644))
	}
	if _, err := PlanCopy(ctx, repo, []string{"many/*"}); err == nil || !strings.Contains(err.Error(), "more than 1000 files") {
		t.Fatalf("many files: %v", err)
	}
	// Up to the limit, paths too long for one command line are checked.
	must(t, os.Remove(filepath.Join(many, "f0")))
	plan, err = PlanCopy(ctx, repo, []string{"many/*"})
	if err != nil || len(plan.Files) != maxCopyFiles {
		t.Fatalf("1000 files: %d %v", len(plan.Files), err)
	}
}
