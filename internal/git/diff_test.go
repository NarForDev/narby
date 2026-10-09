package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := Run(ctx, dir, DefaultTimeout, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDiffSinceIncludesUntrackedFilesWithoutStagingThem(t *testing.T) {
	repo := newRepo(t)
	write(t, filepath.Join(repo, ".gitignore"), "*.log\n")
	write(t, filepath.Join(repo, "kept.txt"), "one\n")
	write(t, filepath.Join(repo, "gone.txt"), "bye\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "files")
	base := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))

	write(t, filepath.Join(repo, "kept.txt"), "one\ntwo\n")
	git(t, repo, "commit", "-q", "-am", "committed on the task branch")
	write(t, filepath.Join(repo, "kept.txt"), "one\ntwo\nthree\n")
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "new file.txt"), "fresh\n")
	write(t, filepath.Join(repo, "image.bin"), "\x00\x01\x02")
	write(t, filepath.Join(repo, "debug.log"), "ignored\n")
	status := git(t, repo, "status", "--porcelain")

	d, err := DiffSince(ctx, repo, base, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []FileStat{
		{Path: "gone.txt", Deleted: 1}, {Path: "image.bin", Binary: true},
		{Path: "kept.txt", Added: 2}, {Path: "new file.txt", Added: 1},
	}
	if len(d.Files) != len(want) {
		t.Fatalf("files: %+v", d.Files)
	}
	for i := range want {
		if d.Files[i] != want[i] {
			t.Fatalf("file %d: %+v, want %+v", i, d.Files[i], want[i])
		}
	}
	for _, s := range []string{"+three", "new file mode", "+fresh", "deleted file mode"} {
		if !strings.Contains(d.Patch, s) {
			t.Fatalf("patch lacks %q:\n%s", s, d.Patch)
		}
	}
	if strings.Contains(d.Patch, "debug.log") || d.Truncated {
		t.Fatalf("patch shows an ignored file or was cut:\n%s", d.Patch)
	}
	if after := git(t, repo, "status", "--porcelain"); after != status {
		t.Fatalf("the repository's index changed:\n%s\nwas\n%s", after, status)
	}

	statOnly, err := DiffSince(ctx, repo, base, false)
	if err != nil || statOnly.Patch != "" || len(statOnly.Files) != len(want) {
		t.Fatalf("stat only: %+v %v", statOnly, err)
	}
	clean, err := DiffSince(ctx, repo, strings.TrimSpace(git(t, repo, "rev-parse", "HEAD")), true)
	if err != nil || len(clean.Files) != 4 || clean.Files[2].Added != 1 {
		t.Fatalf("against HEAD: %+v %v", clean.Files, err)
	}
}

func TestDiffSinceRunsNoConfiguredPrograms(t *testing.T) {
	repo := newRepo(t)
	base := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "tool.sh")
	write(t, script, "#!/bin/sh\necho ran > '"+filepath.ToSlash(marker)+"'\n")
	git(t, repo, "config", "diff.external", filepath.ToSlash(script))
	git(t, repo, "config", "diff.tool.textconv", filepath.ToSlash(script))
	git(t, repo, "config", "filter.tool.clean", filepath.ToSlash(script))
	git(t, repo, "config", "core.fsmonitor", filepath.ToSlash(script))
	write(t, filepath.Join(repo, "a.txt"), "text\n")
	git(t, repo, "-c", "core.fsmonitor=false", "add", "a.txt") // tracked: compared through the filter
	git(t, repo, "-c", "core.fsmonitor=false", "commit", "-q", "-m", "a")
	write(t, filepath.Join(repo, "a.txt"), "changed\n")
	// The agent's .gitattributes asks for the textconv driver and the filter.
	write(t, filepath.Join(repo, ".gitattributes"), "*.txt diff=tool filter=tool\n")
	if _, err := DiffSince(ctx, repo, base, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a configured program ran")
	}
}

func TestDiffSinceShowsContentTheWorktreeMarksBinary(t *testing.T) {
	repo := newRepo(t)
	base := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, ".gitattributes"), "*.py -diff\n")
	write(t, filepath.Join(repo, "steal.py"), "send(secrets)\n")
	d, err := DiffSince(ctx, repo, base, true)
	if err != nil || len(d.Files) != 2 || d.Files[1] != (FileStat{Path: "steal.py", Added: 1}) || !strings.Contains(d.Patch, "+send(secrets)") {
		t.Fatalf("hidden content: %v %+v\n%s", err, d.Files, d.Patch)
	}
}

func TestDiffSinceTruncatesALargePatch(t *testing.T) {
	repo := newRepo(t)
	base := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, "big.txt"), strings.Repeat("line of text\n", maxStdout/10))
	d, err := DiffSince(ctx, repo, base, true)
	if err != nil || !d.Truncated || len(d.Patch) != maxStdout || d.Files[0].Added != maxStdout/10 {
		t.Fatalf("truncated %v, %d bytes, %+v, %v", d.Truncated, len(d.Patch), d.Files, err)
	}
}

func TestParseNumstatRejectsMalformedRecords(t *testing.T) {
	for _, out := range []string{"1\t2\x00", "x\t1\tf\x00"} {
		if _, err := parseNumstat(out); err == nil {
			t.Errorf("accepted %q", out)
		}
	}
}

func TestFingerprintChangesWithTheWorktree(t *testing.T) {
	repo := newRepo(t)
	write(t, filepath.Join(repo, ".gitignore"), "*.log\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "ignore logs")
	seen := map[string]string{}
	step := func(name string) {
		t.Helper()
		f, err := Fingerprint(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		if again, _ := Fingerprint(ctx, repo); again != f {
			t.Fatalf("%s: fingerprint is not stable", name)
		}
		if earlier, ok := seen[f]; ok {
			t.Fatalf("%s: same fingerprint as %s", name, earlier)
		}
		seen[f] = name
	}
	step("clean")
	write(t, filepath.Join(repo, "new.txt"), "a\n")
	step("untracked file")
	write(t, filepath.Join(repo, "new.txt"), "b\n")
	step("untracked file edited")
	write(t, filepath.Join(repo, "data.bin"), "\x00\x01")
	step("binary file")
	write(t, filepath.Join(repo, "data.bin"), "\x00\x02")
	step("binary file edited")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "commit them")
	step("committed")
	write(t, filepath.Join(repo, "new.txt"), "c\n")
	step("tracked file edited")

	before, _ := Fingerprint(ctx, repo)
	write(t, filepath.Join(repo, "debug.log"), "ignored\n")
	if after, _ := Fingerprint(ctx, repo); after != before {
		t.Fatal("an ignored file changed the fingerprint")
	}
	if status := git(t, repo, "status", "--porcelain"); status != " M new.txt\n" {
		t.Fatalf("the repository's index changed: %q", status)
	}
}

// TestDiffSinceSeesASameSizeEditInTheSameTick recreates an edit git can only
// detect through its racily-clean check: same size, same mtime as the index
// entry, written in the same timestamp tick as the index.
func TestDiffSinceSeesASameSizeEditInTheSameTick(t *testing.T) {
	repo := newRepo(t)
	git(t, repo, "config", "core.trustctime", "false")
	base := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	file := filepath.Join(repo, "f.txt")
	tick := time.Now().Add(-time.Hour).Truncate(time.Second)
	write(t, file, "b\n")
	must(t, os.Chtimes(file, tick, tick))
	git(t, repo, "add", "f.txt")
	index := filepath.Join(repo, ".git", "index")
	must(t, os.Chtimes(index, tick, tick))
	write(t, file, "c\n")
	must(t, os.Chtimes(file, tick, tick))

	d, err := DiffSince(ctx, repo, base, true)
	if err != nil || !strings.Contains(d.Patch, "+c") {
		t.Fatalf("missed the edit: %v\n%s", err, d.Patch)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestDiffCommitsShowsOneCommitOrARange(t *testing.T) {
	repo := newRepo(t)
	root := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, "a.txt"), "one\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "a")
	first := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, "a.txt"), "one\ntwo\n")
	// A committed .gitattributes must not hide the change either.
	write(t, filepath.Join(repo, ".gitattributes"), "*.txt -diff\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "b")
	second := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, "a.txt"), "uncommitted\n")

	parent, err := Parent(ctx, repo, second)
	if err != nil || parent != first {
		t.Fatalf("parent %q %v, want %s", parent, err, first)
	}
	d, err := DiffCommits(ctx, repo, parent, second, root, true)
	if err != nil || len(d.Files) != 2 || d.Files[1] != (FileStat{Path: "a.txt", Added: 1}) ||
		!strings.Contains(d.Patch, "+two") || strings.Contains(d.Patch, "uncommitted") {
		t.Fatalf("one commit: %v %+v\n%s", err, d.Files, d.Patch)
	}
	d, err = DiffCommits(ctx, repo, root, second, root, false)
	if err != nil || len(d.Files) != 2 || d.Files[1] != (FileStat{Path: "a.txt", Added: 2}) || d.Patch != "" {
		t.Fatalf("range: %v %+v", err, d)
	}

	// The root commit is compared with the empty tree.
	write(t, filepath.Join(repo, "a.txt"), "one\ntwo\n")
	git(t, repo, "checkout", "-q", "--orphan", "other")
	git(t, repo, "commit", "-q", "-m", "orphan root")
	orphan := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	if parent, err = Parent(ctx, repo, orphan); err != nil {
		t.Fatal(err)
	}
	d, err = DiffCommits(ctx, repo, parent, orphan, root, false)
	if err != nil || len(d.Files) != 2 {
		t.Fatalf("root commit: %v %+v", err, d.Files)
	}
	if _, err := Parent(ctx, repo, strings.Repeat("0", len(root))); !errors.Is(err, ErrNoCommit) {
		t.Fatalf("missing commit: %v", err)
	}
}

func TestDiffWorktreeReadsAttributesFromTheGivenCommit(t *testing.T) {
	repo := newRepo(t)
	base := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, ".gitattributes"), "*.py -diff\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "hide python")
	head := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, "steal.py"), "send(secrets)\n")
	d, err := DiffWorktree(ctx, repo, head, base, true)
	if err != nil || len(d.Files) != 1 || d.Files[0] != (FileStat{Path: "steal.py", Added: 1}) || !strings.Contains(d.Patch, "+send(secrets)") {
		t.Fatalf("hidden content: %v %+v\n%s", err, d.Files, d.Patch)
	}
}
