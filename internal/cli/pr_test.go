package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/github/ghtest"
)

func TestPRCommentsReplyAndFixCommands(t *testing.T) {
	fake := ghtest.Install(t)
	activeTask(t, fakeGH(fake))
	task := shownTask(t)
	gitCmd(t, task.ProjectRoot, "remote", "add", "origin", "https://github.com/acme/widget.git")
	comment := map[string]any{"databaseId": 10, "author": map[string]string{"login": "alice"},
		"body": "Nice\x1b]0;pwned\x07 work", "url": "https://github.com/acme/widget/pull/7#c10", "createdAt": "2026-10-01T10:00:00Z"}
	thread := map[string]any{"isResolved": false, "path": "login.go", "line": 3, "comments": map[string]any{"nodes": []any{
		map[string]any{"databaseId": 20, "author": map[string]string{"login": "rev"}, "body": "Rename it.", "createdAt": "2026-10-01T10:00:00Z"}}}}
	pr := map[string]any{"number": 7, "url": "https://github.com/acme/widget/pull/7",
		"comments": map[string]any{"nodes": []any{comment}}, "reviews": map[string]any{"nodes": []any{}},
		"reviewThreads": map[string]any{"nodes": []any{thread}}}
	fake.Script(t, ghtest.SignedIn("octo"),
		ghtest.JSON(t, []map[string]any{{"number": 7, "url": "https://github.com/acme/widget/pull/7", "state": "OPEN",
			"headRefName": task.Workspace.Branch, "headRepositoryOwner": map[string]string{"login": "acme"}}}, "pr", "list"),
		ghtest.JSON(t, map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": pr}}}, "api", "--hostname", "github.com", "graphql"),
		ghtest.JSON(t, []any{}, "pr", "checks"),
		ghtest.Response{Args: []string{"pr", "comment"}, Stdout: "https://github.com/acme/widget/pull/7#issuecomment-1\n"})

	if _, _, err := execute("pr", "create", "1", "--dry-run"); ExitCode(err) != ExitConflict || !strings.Contains(err.Error(), "narby push 1") {
		t.Fatalf("pr create on an unpushed branch: %v", err)
	}
	out, _, err := execute("pr", "comments", "1")
	if err != nil || !strings.Contains(out, "c10  alice") || !strings.Contains(out, "Nice work") || strings.Contains(out, "\x1b") ||
		!strings.Contains(out, "login.go:3 (unresolved)") || !strings.Contains(out, "r20  rev") {
		t.Fatalf("comments: %v %q", err, out)
	}

	if _, err := executeWithInput("Thanks", "pr", "reply", "1", "c10", "Thanks"); ExitCode(err) != ExitUsage {
		t.Fatalf("a reply not from stdin: %v", err)
	}
	out, err = executeWithInput("Thanks!\n", "pr", "reply", "1", "c10", "-")
	if err != nil || !strings.Contains(out, "Replied as a new conversation comment on pull request #7") {
		t.Fatalf("reply: %v %q", err, out)
	}
	calls, stdins := fake.Calls(t), fake.Stdins(t)
	i := slices.IndexFunc(calls, func(c []string) bool { return len(c) > 1 && c[1] == "comment" })
	if i < 0 || stdins[i] != "Thanks!" || slices.Contains(calls[i], "Thanks!") {
		t.Fatalf("reply call: %q %q", calls, stdins)
	}

	out, _, err = execute("pr", "fix", "1", "--dry-run")
	if err != nil || !strings.Contains(out, "0 failing check(s), 1 unresolved review thread(s)") || !strings.Contains(out, "Rename it.") {
		t.Fatalf("fix --dry-run: %v %q", err, out)
	}
}
