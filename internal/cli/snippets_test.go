package cli

import (
	"bytes"
	"strings"
	"testing"
)

func executeWithInput(input string, args ...string) (string, error) {
	var out bytes.Buffer
	command := NewCommand("test-version")
	command.SetIn(strings.NewReader(input))
	command.SetOut(&out)
	command.SetErr(&out)
	command.SetArgs(args)
	err := command.Execute()
	return out.String(), err
}

func TestSnippetCommandsAndChatWithASnippet(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("snippet", "list"); err != nil || !strings.HasPrefix(out, "No snippets.") {
		t.Fatalf("empty list: %v %q", err, out)
	}
	out, _, err := execute("snippet", "add", "review", "Review {{ file }} for {{kind}} bugs in {{file}}")
	if err != nil || out != "Saved snippet review with parameters file, kind\n" {
		t.Fatalf("add: %v %q", err, out)
	}
	out, err = executeWithInput("Write tests\nfor everything\n", "snippet", "add", "tests", "-")
	if err != nil || out != "Saved snippet tests\n" {
		t.Fatalf("add from stdin: %v %q", err, out)
	}
	if out, _, err := execute("snippet", "list", "zzz"); err != nil || out != "No snippets match \"zzz\".\n" {
		t.Fatalf("list without a match: %v %q", err, out)
	}
	out, _, err = execute("snippet", "list", "BUGS")
	if err != nil || !strings.Contains(out, "review  file, kind") || strings.Contains(out, "tests") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if out, _, err := execute("snippet", "show", "tests"); err != nil || out != "Write tests\nfor everything\n" {
		t.Fatalf("show: %v %q", err, out)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--snippet", "review", "--set", "file=a.go"}, "needs --set for: kind"},
		{[]string{"--snippet", "review", "--set", "file=a.go", "--set", "kind=x", "--set", "typo=1"}, `no parameter "typo"`},
		{[]string{"--snippet", "review", "--set", "file"}, "invalid --set"},
		{[]string{"hi", "--set", "file=a"}, "--set needs --snippet"},
		{[]string{"--snippet", "nope"}, "not found"},
	} {
		if _, _, err := execute(append([]string{"chat", "1"}, c.args...)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("chat %v: %v, want %q", c.args, err, c.want)
		}
	}
	out, _, err = execute("chat", "1", "and add a test", "--snippet", "review", "--set", "file=login.go", "--set", "kind={{race}}")
	if err != nil || !strings.Contains(out, "› Review login.go for {{race}} bugs in login.go\n\nand add a test") {
		t.Fatalf("chat with snippet: %v\n%s", err, out)
	}

	if out, _, err := execute("snippet", "rm", "review"); err != nil || out != "Removed snippet review\n" {
		t.Fatalf("rm: %v %q", err, out)
	}
	if _, _, err := execute("snippet", "rm", "review"); err == nil {
		t.Fatal("removed twice")
	}
}
