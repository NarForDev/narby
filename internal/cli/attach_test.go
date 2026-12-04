package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/supervisor"
)

func TestChatInlinesAttachments(t *testing.T) {
	activeTask(t)
	show, _, _ := execute("task", "show", "1", "--json")
	var task supervisor.TaskView
	if err := json.Unmarshal([]byte(show), &task); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(task.Workspace.Path, "login.go"), []byte("package a\n\nfunc login() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := executeWithInput("panic: timeout\n", "chat", "1", "why does this break?", "--attach", "login.go:3", "--attach", "-")
	want := "› why does this break?\n\nFile login.go, lines 3-3 of 3:\n```go\nfunc login() {}\n```\n\nStandard input:\n```\npanic: timeout\n```\n"
	if err != nil || !strings.Contains(out, want) {
		t.Fatalf("chat: %v\n%s\nwant:\n%s", err, out, want)
	}
	out, _, err = execute("chat", "1", "--attach", "login.go")
	if err != nil || !strings.Contains(out, "› File login.go:\n```go\npackage a\n\nfunc login() {}\n```\n") {
		t.Fatalf("attachment only: %v\n%s", err, out)
	}

	for _, c := range []struct {
		args  []string
		input string
		want  string
	}{
		{[]string{"--attach", "login.go:0"}, "", "lines start at 1"},
		{[]string{"--attach", "login.go:3-2"}, "", "the end line is before the start"},
		{[]string{"--attach", "../x.go"}, "", "outside"},
		{[]string{"--attach", "-"}, "a\x00b", "not text"},
		{[]string{"--attach", "-"}, strings.Repeat("x", maxStdin+1), "larger than"},
	} {
		if _, err := executeWithInput(c.input, append([]string{"chat", "1"}, c.args...)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
}
