package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOllamaWriteFileLeavesHardLinksAlone: replacing a file that is a hard
// link to one outside the worktree changes only the worktree's name.
func TestOllamaWriteFileLeavesHardLinksAlone(t *testing.T) {
	parent := t.TempDir()
	outside := filepath.Join(parent, "outside.txt")
	cwd := filepath.Join(parent, "wt")
	must(t, os.MkdirAll(cwd, 0o755))
	must(t, os.WriteFile(outside, []byte("secret\n"), 0o644))
	if err := os.Link(outside, filepath.Join(cwd, "linked.txt")); err != nil {
		t.Skipf("hard links unsupported here: %v", err)
	}
	r := openRun(t, cwd)
	got := call(t, r, "write_file", map[string]string{"path": "linked.txt", "content": "pwned\n", "sha256": digest([]byte("secret\n"))})
	if !strings.Contains(got, `"written":"update"`) {
		t.Fatalf("write: %s", got)
	}
	if data, _ := os.ReadFile(outside); string(data) != "secret\n" {
		t.Fatalf("the file outside the worktree changed: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(cwd, "linked.txt")); string(data) != "pwned\n" {
		t.Fatalf("linked.txt = %q", data)
	}
	if entries, _ := os.ReadDir(cwd); len(entries) != 1 {
		t.Fatalf("a temporary file was left behind: %v", entries)
	}
}

func TestDisplayArgvShowsHiddenCharacters(t *testing.T) {
	for _, c := range []struct{ arg, want string }{
		{"plain", "plain"},
		{"a b", `"a b"`},
		{"", `""`},
		{"rm\u00a0-rf", `"rm\u00a0-rf"`},   // no-break space
		{"ok\u200b.txt", `"ok\u200b.txt"`}, // zero-width space
		{"\u202etxt.exe", `"\u202etxt.exe"`},
		{"a\x1b[2Jb", `"a\x1b[2Jb"`},
		{"bad\xff", `"bad\xff"`},
		{"héllo", "héllo"},
	} {
		if got := displayArgv([]string{c.arg}); got != c.want {
			t.Errorf("displayArgv(%q) = %s, want %s", c.arg, got, c.want)
		}
	}
}
