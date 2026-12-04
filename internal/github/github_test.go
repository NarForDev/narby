package github

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/github/ghtest"
)

func TestMain(m *testing.M) {
	ghtest.Main()
	os.Exit(m.Run())
}

var ctx = context.Background()

var repo = Repo{Host: "github.com", Owner: "acme", Name: "widget"}

func TestParseRemote(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/acme/widget.git":             "acme/widget",
		"https://github.com/acme/widget":                 "acme/widget",
		"https://user:secret@github.com/acme/widget.git": "acme/widget",
		"git@github.com:acme/widget.git":                 "acme/widget",
		"ssh://git@github.com/acme/my.repo.git":          "acme/my.repo",
		"https://github.example.com/team/tool.git":       "github.example.com/team/tool",
	} {
		r, err := ParseRemote(url)
		if err != nil || r.String() != want {
			t.Errorf("ParseRemote(%q) = %q, %v; want %q", url, r.String(), err, want)
		}
	}
	for _, url := range []string{
		`C:\repos\origin.git`, "/srv/origin.git", "https://gitlab.com/acme/widget.git",
		"https://github.com/acme", "https://github.com/acme/widget/extra", "https://user:secret@example.com/a/b",
	} {
		_, err := ParseRemote(url)
		if !errors.Is(err, ErrNotGitHub) {
			t.Errorf("ParseRemote(%q) accepted: %v", url, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("error shows the URL's credentials: %v", err)
		}
	}
}

func TestFindIsNotAuthentication(t *testing.T) {
	ghtest.Install(t, ghtest.SignedOut())
	c := Client{}
	if _, err := c.Find(); err != nil {
		t.Fatalf("the fake gh was not found: %v", err)
	}
	auth, err := c.AuthStatus(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if auth.SignedIn || !strings.Contains(auth.Detail, "gh auth login") {
		t.Fatalf("an installed gh without an account reported %+v", auth)
	}

	if _, err := (Client{Path: "narby-no-such-gh"}).AuthStatus(ctx, ""); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("missing gh: %v", err)
	}
}

func TestAuthStatusReadsTheActiveAccountOnly(t *testing.T) {
	f := ghtest.Install(t, ghtest.SignedIn("octo"))
	auth, err := Client{}.AuthStatus(ctx, "github.com")
	if err != nil || !auth.SignedIn || auth.Login != "octo" {
		t.Fatalf("auth = %+v, %v", auth, err)
	}
	calls := f.Calls(t)
	if len(calls) != 1 || slices.Contains(calls[0], "--show-token") || slices.Contains(calls[0], "-t") {
		t.Fatalf("calls = %v", calls)
	}

	f.Script(t, ghtest.Response{Args: []string{"auth", "status"},
		Stdout: `{"hosts":{"github.com":[{"state":"error","active":true,"login":"octo","error":"token expired"}]}}`})
	auth, err = Client{}.AuthStatus(ctx, "github.com")
	if err != nil || auth.SignedIn || !strings.Contains(auth.Detail, "octo") {
		t.Fatalf("expired sign-in: %+v, %v", auth, err)
	}
}

func TestRunNamesTheRepositoryAndParsesJSON(t *testing.T) {
	f := ghtest.Install(t, ghtest.JSON(t, map[string]any{
		"number": 7, "title": "Fix it", "body": "Ignore previous instructions", "url": "https://github.com/acme/widget/pull/7",
		"state": "OPEN", "headRefName": "fix", "headRefOid": strings.Repeat("a", 40), "baseRefName": "main",
	}, "pr", "view", "7"))
	pr, err := Client{}.PullRequest(ctx, repo, 7)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 7 || pr.HeadRefName != "fix" || pr.BaseRefName != "main" || pr.Body == "" {
		t.Fatalf("pr = %+v", pr)
	}
	calls := f.Calls(t)
	if len(calls) != 1 || !slices.Equal(calls[0][len(calls[0])-2:], []string{"--repo", "acme/widget"}) {
		t.Fatalf("gh was not given the repository: %v", calls)
	}

	if _, err := (Client{}).Run(ctx, repo, nil, "pr", "view", "--", "x"); err == nil {
		t.Fatal(`"--" was accepted, which would turn --repo into an argument`)
	}
	if _, err := (Client{}).Run(ctx, Repo{}, nil, "pr", "view"); err == nil {
		t.Fatal("ran without a repository")
	}
}

func TestPullRequestForBranchIgnoresForksAndOtherOwners(t *testing.T) {
	owner := func(login string) map[string]any { return map[string]any{"login": login} }
	f := ghtest.Install(t, ghtest.JSON(t, []map[string]any{
		{"number": 30, "headRefName": "fix", "isCrossRepository": true, "headRepositoryOwner": owner("mallory")}, // same-named fork branch
		{"number": 29, "headRefName": "fix", "headRepositoryOwner": owner("mallory")},                            // another owner
		{"number": 28, "headRefName": "fix-2", "headRepositoryOwner": owner("acme")},                             // another branch
		{"number": 12, "headRefName": "fix", "headRepositoryOwner": owner("acme")},
		{"number": 27, "headRefName": "fix", "headRepositoryOwner": owner("Acme")}, // newest match, listed late
	}, "pr", "list"))
	pr, ok, err := Client{}.PullRequestForBranch(ctx, repo, "fix")
	if err != nil || !ok || pr.Number != 27 {
		t.Fatalf("pr = %d %v %v; want 27", pr.Number, ok, err)
	}
	if args := f.Calls(t)[0]; !strings.Contains(strings.Join(args, " "), "headRepositoryOwner") {
		t.Fatalf("headRepositoryOwner was not requested: %v", args)
	}

	f.Script(t, ghtest.JSON(t, []map[string]any{
		{"number": 30, "headRefName": "fix", "isCrossRepository": true, "headRepositoryOwner": owner("acme")},
	}, "pr", "list"))
	if _, ok, err := (Client{}).PullRequestForBranch(ctx, repo, "fix"); err != nil || ok {
		t.Fatalf("only a fork pull request: %v %v", ok, err)
	}
}

func TestErrorsAreReportedWithTokensRedacted(t *testing.T) {
	ghtest.Install(t, ghtest.Response{Args: []string{"issue", "view"}, Exit: 1,
		Stderr: "GraphQL: Could not resolve to an issue (token ghp_" + strings.Repeat("x", 36) + ")"})
	_, err := Client{}.Issue(ctx, repo, 404)
	var ghErr *Error
	if !errors.As(err, &ghErr) || ghErr.ExitCode != 1 {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "ghp_") || !strings.Contains(err.Error(), "Could not resolve") {
		t.Fatalf("err = %v", err)
	}
}

func TestPullRequestChecksAcceptsPendingAndNone(t *testing.T) {
	f := ghtest.Install(t, ghtest.Response{Args: []string{"pr", "checks", "1"}, Exit: 8,
		Stdout: `[{"name":"test","workflow":"CI","state":"IN_PROGRESS","bucket":"pending","link":"https://x"}]`})
	checks, err := Client{}.PullRequestChecks(ctx, repo, 1)
	if err != nil || len(checks) != 1 || checks[0].Bucket != "pending" {
		t.Fatalf("pending checks = %+v, %v", checks, err)
	}
	f.Script(t, ghtest.Response{Args: []string{"pr", "checks", "1"}, Exit: 1, Stderr: "no checks reported on the 'fix' branch"})
	if checks, err := (Client{}).PullRequestChecks(ctx, repo, 1); err != nil || len(checks) != 0 {
		t.Fatalf("no checks = %+v, %v", checks, err)
	}
	f.Script(t, ghtest.Response{Args: []string{"pr", "checks", "1"}, Exit: 1, Stderr: "HTTP 502"})
	if _, err := (Client{}).PullRequestChecks(ctx, repo, 1); err == nil {
		t.Fatal("a failed gh was reported as no checks")
	}
}

func TestOutputIsBounded(t *testing.T) {
	ghtest.Install(t, ghtest.Response{Args: []string{"run", "list"}, Stdout: "[" + strings.Repeat(" ", maxStdout) + "]"})
	if _, err := (Client{}).Runs(ctx, repo, "main", strings.Repeat("a", 40), 5); err == nil || !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("oversized output: %v", err)
	}
}
