package supervisor

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/github"
	"github.com/NarForDev/narby/internal/github/ghtest"
	"github.com/NarForDev/narby/internal/store"
)

func TestNextPollBacksOffAndWaitsForTheRateLimit(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		failures int
		resume   time.Time
		want     time.Duration
	}{
		{0, time.Time{}, 2 * time.Minute},
		{1, time.Time{}, 4 * time.Minute},
		{3, time.Time{}, 16 * time.Minute},
		{20, time.Time{}, time.Hour},
		{0, now.Add(30 * time.Minute), 30 * time.Minute},
		{0, now.Add(time.Minute), 2 * time.Minute},
	} {
		if got := nextPoll(2*time.Minute, tc.failures, tc.resume, now); got != tc.want {
			t.Errorf("nextPoll(failures %d, resume %v) = %s, want %s", tc.failures, tc.resume.Sub(now), got, tc.want)
		}
	}
	if got := nextPoll(2*time.Hour, 3, time.Time{}, now); got != 2*time.Hour {
		t.Errorf("a long interval is never shortened: %s", got)
	}
}

func TestIsRateLimited(t *testing.T) {
	for stderr, want := range map[string]bool{
		"GraphQL: API rate limit exceeded for user ID 1.":             true,
		"You have exceeded a secondary rate limit":                    true,
		"was submitted too quickly":                                   true,
		"GraphQL: Could not resolve to a PullRequest with the number": false,
	} {
		if got := github.IsRateLimited(&github.Error{Stderr: stderr}); got != want {
			t.Errorf("%q: %v", stderr, got)
		}
	}
	if github.IsRateLimited(errors.New("rate limit")) {
		t.Error("a non-gh error counted")
	}
}

type ghComment struct {
	ID     string            `json:"id"`
	Author map[string]string `json:"author"`
	URL    string            `json:"url"`
}

func rateLimit(t *testing.T, remaining int) ghtest.Response {
	reset := time.Now().Add(20 * time.Minute).Unix()
	q := map[string]int64{"limit": 5000, "remaining": int64(remaining), "reset": reset}
	return ghtest.JSON(t, map[string]any{"resources": map[string]any{"core": q, "graphql": q}}, "api", "--hostname", "github.com", "rate_limit")
}

func pollScript(t *testing.T, branch string, remaining int, check string, comments ...string) []ghtest.Response {
	var cs []ghComment
	for _, id := range comments {
		cs = append(cs, ghComment{ID: id, Author: map[string]string{"login": "rev\x1b[31m"}, URL: "https://github.com/acme/widget/pull/7#" + id})
	}
	return []ghtest.Response{ghtest.SignedIn("octo"), rateLimit(t, remaining),
		ghtest.JSON(t, []map[string]any{{"number": 7, "state": "OPEN", "headRefName": branch, "url": "https://github.com/acme/widget/pull/7",
			"headRepositoryOwner": map[string]string{"login": "acme"}}}, "pr", "list"),
		ghtest.JSON(t, map[string]any{"number": 7, "state": "OPEN", "url": "https://github.com/acme/widget/pull/7", "reviewDecision": "",
			"comments": cs, "reviews": []any{}}, "pr", "view", "7"),
		ghtest.JSON(t, []map[string]any{{"name": "test", "bucket": check}}, "pr", "checks", "7"),
	}
}

func TestPollRecordsEachChangeOnceAndOnlyReads(t *testing.T) {
	dir := stateDir(t)
	serveConfig(t, dir, Config{})
	repo, _ := newGitHubRepo(t)
	task := startedTask(t, dir, repo)
	branch := task.Workspace.Branch
	project := task.ProjectID
	fake := ghtest.Install(t, pollScript(t, branch, 4000, "pass", "c1")...)

	poll := func(wantEvents int) PollResult {
		t.Helper()
		var r PollResult
		must(t, call(t, dir, "github.poll", repoIDParams{Repo: project}, &r))
		if r.Events != wantEvents || r.PullsRead != 1 {
			t.Fatalf("poll: %+v, want %d events", r, wantEvents)
		}
		return r
	}
	poll(1) // the pull request is found; its existing comment is not replayed
	poll(0)
	fake.Script(t, pollScript(t, branch, 4000, "fail", "c1", "c2")...)
	poll(2) // a new comment and failing checks
	poll(0)

	var events []store.GitHubEvent
	must(t, call(t, dir, "github.events", eventsParams{Task: task.ID}, &events))
	if len(events) != 3 || events[0].Kind == events[1].Kind || events[2].Kind != "pr" {
		t.Fatalf("events: %+v", events)
	}
	for _, e := range events {
		if strings.Contains(e.Summary, "\x1b") || strings.Contains(e.Summary, "rev") {
			t.Errorf("an invalid login reached the summary: %q", e.Summary)
		}
	}
	var attention []store.Attention
	must(t, call(t, dir, "attention.list", nil, &attention))
	if i := slices.IndexFunc(attention, func(a store.Attention) bool { return a.TaskID == task.ID }); i < 0 || attention[i].GitHubUnseen != 3 {
		t.Fatalf("attention: %+v", attention)
	}
	must(t, call(t, dir, "attention.seen", taskParams{Task: task.ID}, nil))
	must(t, call(t, dir, "attention.list", nil, &attention))
	if i := slices.IndexFunc(attention, func(a store.Attention) bool { return a.TaskID == task.ID }); i >= 0 && attention[i].GitHubUnseen != 0 {
		t.Fatalf("attention after seeing the task: %+v", attention[i])
	}

	// Near the rate limit, a poll reads nothing else and says when to resume.
	fake.Script(t, pollScript(t, branch, 50, "pass", "c1", "c2", "c3")...)
	before := len(fake.Calls(t))
	var r PollResult
	must(t, call(t, dir, "github.poll", repoIDParams{Repo: project}, &r))
	if !r.RateLimited || r.ResumeAt == nil || r.PullsRead != 0 {
		t.Fatalf("rate-limited poll: %+v", r)
	}
	for _, args := range fake.Calls(t)[before:] {
		if args[0] == "pr" {
			t.Errorf("a rate-limited poll ran %v", args)
		}
	}

	// A rate-limit refusal from GitHub is an error the loop backs off from.
	fake.Script(t, ghtest.SignedIn("octo"), rateLimit(t, 4000),
		ghtest.Response{Args: []string{"pr", "list"}, Exit: 1, Stderr: "GraphQL: API rate limit exceeded for user ID 1."})
	if err := call(t, dir, "github.poll", repoIDParams{Repo: project}, nil); errCode(err) != "github" || !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("rate-limited request: %v", err)
	}

	for _, args := range fake.Calls(t) {
		if args[0] != "auth" && args[0] != "api" && !slices.Contains(args, "acme/widget") {
			t.Errorf("gh ran without the repository: %v", args)
		}
		if args[0] == "api" && !slices.Equal(args, []string{"api", "--hostname", "github.com", "rate_limit"}) {
			t.Errorf("unexpected API call: %v", args)
		}
		if slices.ContainsFunc(args, func(a string) bool {
			return a == "merge" || a == "edit" || a == "comment" || a == "create" || a == "review" || a == "-X" || a == "--method"
		}) {
			t.Errorf("polling asked gh to change something: %v", args)
		}
	}
}

func TestWatchPollsInTheBackgroundAndStopsWithTheSupervisor(t *testing.T) {
	old := minPollInterval
	minPollInterval = time.Second
	t.Cleanup(func() { minPollInterval = old })

	dir := stateDir(t)
	serveConfig(t, dir, Config{})
	repo, _ := newGitHubRepo(t)
	task := startedTask(t, dir, repo)
	fake := ghtest.Install(t, pollScript(t, task.Workspace.Branch, 4000, "pass")...)
	var st WatchStatus
	must(t, call(t, dir, "github.watch", watchParams{Repo: task.ProjectID}, &st))
	if st.IntervalSeconds != int64(defaultPollInterval/time.Second) {
		t.Fatalf("default watch: %+v", st)
	}

	// Below the minimum is refused.
	minPollInterval = time.Minute
	if err := call(t, dir, "github.watch", watchParams{Repo: task.ProjectID, IntervalSeconds: 5}, nil); errCode(err) != "bad_request" {
		t.Fatalf("a 5s interval: %v", err)
	}
	minPollInterval = time.Second
	must(t, call(t, dir, "github.watch", watchParams{Repo: task.ProjectID, IntervalSeconds: 1}, nil))
	polls := func() int {
		n := 0
		for _, args := range fake.Calls(t) {
			if args[0] == "api" {
				n++
			}
		}
		return n
	}
	deadline := time.Now().Add(20 * time.Second)
	for polls() < 3 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if polls() < 3 {
		t.Fatalf("the watch polled %d times", polls())
	}
	var watches []WatchStatus
	must(t, call(t, dir, "github.watches", nil, &watches))
	if len(watches) != 1 || watches[0].IntervalSeconds != 1 || watches[0].LastPoll == nil || watches[0].LastError != "" {
		t.Fatalf("watches: %+v", watches)
	}
	var events []store.GitHubEvent
	must(t, call(t, dir, "github.events", eventsParams{Task: task.ID}, &events))
	if len(events) != 1 {
		t.Fatalf("repeated polls recorded %d events, want 1: %+v", len(events), events)
	}

	var unwatched map[string]bool
	must(t, call(t, dir, "github.unwatch", repoIDParams{Repo: task.ProjectID}, &unwatched))
	if !unwatched["watched"] {
		t.Fatalf("unwatch: %v", unwatched)
	}
	time.Sleep(100 * time.Millisecond) // a poll in flight finishes
	n := polls()
	time.Sleep(2500 * time.Millisecond)
	if polls() != n {
		t.Fatal("polling continued after unwatch")
	}
	must(t, call(t, dir, "github.watches", nil, &watches))
	if len(watches) != 0 {
		t.Fatalf("watches after unwatch: %+v", watches)
	}
	must(t, call(t, dir, "github.unwatch", repoIDParams{Repo: task.ProjectID}, &unwatched))
	if unwatched["watched"] {
		t.Fatalf("unwatch of an unwatched repository: %v", unwatched)
	}
	// Watching again; the supervisor's shutdown (test cleanup) must end the loop.
	must(t, call(t, dir, "github.watch", watchParams{Repo: task.ProjectID, IntervalSeconds: 1}, nil))
}
