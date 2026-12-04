package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NarForDev/narby/internal/github"
	"github.com/NarForDev/narby/internal/store"
)

const (
	defaultPollInterval = 5 * time.Minute
	maxPollBackoff      = time.Hour
	// rateReserve is how many requests a poll leaves the account: below it,
	// polling waits for the rate limit to reset.
	rateReserve = 100
	// maxPollEvents bounds the events one poll records for a task.
	maxPollEvents = 20
	maxEventList  = 200
)

// minPollInterval is the shortest polling interval allowed. Tests shorten it.
var minPollInterval = time.Minute

type watchParams struct {
	Repo            int64 `json:"repo"`
	IntervalSeconds int64 `json:"interval_seconds"` // the default if 0
}

type repoIDParams struct {
	Repo int64 `json:"repo"`
}

type eventsParams struct {
	Task  int64 `json:"task"`
	Limit int   `json:"limit"`
}

// WatchStatus is a polled repository and how its polling is going.
type WatchStatus struct {
	Repo            int64      `json:"repo"`
	Name            string     `json:"name"`
	IntervalSeconds int64      `json:"interval_seconds"`
	LastPoll        *time.Time `json:"last_poll,omitempty"`
	NextPoll        *time.Time `json:"next_poll,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	LastEvents      int        `json:"last_events"` // events the last poll recorded
}

// PollResult is one poll of a repository's task pull requests.
type PollResult struct {
	Repo        int64      `json:"repo"`
	PullsRead   int        `json:"pulls_read"`
	Events      int        `json:"events"`
	RateLimited bool       `json:"rate_limited"`        // the poll was skipped to stay within the rate limit
	ResumeAt    *time.Time `json:"resume_at,omitempty"` // when the rate limit resets
}

// watcher runs one polling loop per watched repository, until the
// supervisor stops or the repository is unwatched.
type watcher struct {
	mu     sync.Mutex
	loops  map[int64]*watchLoop
	wg     sync.WaitGroup
	pollMu sync.Mutex // one poll at a time
}

type watchLoop struct {
	cancel context.CancelFunc
	status WatchStatus
}

func (s *supervisor) watchHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"github.watch":   with(s.watchRepo),
		"github.unwatch": with(s.unwatchRepo),
		"github.watches": func(json.RawMessage) (any, error) { return s.watches() },
		"github.poll": with(func(p repoIDParams) (any, error) {
			if _, err := s.store.Project(p.Repo); err != nil {
				return nil, fmt.Errorf("repo %d: %w", p.Repo, err)
			}
			defer s.track()()
			r, err := s.pollRepo(s.ops, p.Repo)
			if err != nil {
				return nil, githubError(err)
			}
			return r, nil
		}),
		"github.events": with(s.githubEvents),
	}
}

func (s *supervisor) watchRepo(p watchParams) (any, error) {
	interval := time.Duration(p.IntervalSeconds) * time.Second
	if p.IntervalSeconds == 0 {
		interval = defaultPollInterval
	}
	if interval < minPollInterval || interval > 24*time.Hour {
		return nil, badRequest("the polling interval must be from %s to 24h", minPollInterval)
	}
	project, err := s.store.Project(p.Repo)
	if err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.Repo, err)
	}
	if _, err := s.githubReady(project.Root); err != nil {
		return nil, err
	}
	if err := s.store.SetGitHubWatch(project.ID, interval); err != nil {
		return nil, err
	}
	s.startWatch(store.GitHubWatch{ProjectID: project.ID, Interval: interval})
	return s.watchStatus(project.ID)
}

func (s *supervisor) unwatchRepo(p repoIDParams) (any, error) {
	if _, err := s.store.Project(p.Repo); err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.Repo, err)
	}
	stored, err := s.store.GitHubWatches()
	if err != nil {
		return nil, err
	}
	watched := false
	for _, w := range stored {
		watched = watched || w.ProjectID == p.Repo
	}
	s.stopWatch(p.Repo)
	return map[string]bool{"watched": watched}, s.store.RemoveGitHubWatch(p.Repo)
}

func (s *supervisor) watches() ([]WatchStatus, error) {
	stored, err := s.store.GitHubWatches()
	if err != nil {
		return nil, err
	}
	out := []WatchStatus{}
	for _, w := range stored {
		st, err := s.watchStatus(w.ProjectID)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *supervisor) watchStatus(project int64) (WatchStatus, error) {
	p, err := s.store.Project(project)
	if err != nil {
		return WatchStatus{}, err
	}
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	st := WatchStatus{Repo: project}
	if loop := s.watch.loops[project]; loop != nil {
		st = loop.status
	}
	st.Name = p.Name
	return st, nil
}

// startWatches starts polling every watched repository.
func (s *supervisor) startWatches() {
	watches, err := s.store.GitHubWatches()
	if err != nil {
		log.Printf("github watches: %v", err)
		return
	}
	for _, w := range watches {
		s.startWatch(w)
	}
}

// startWatch starts, or restarts with a new interval, a repository's loop.
func (s *supervisor) startWatch(w store.GitHubWatch) {
	s.stopWatch(w.ProjectID)
	ctx, cancel := context.WithCancel(s.ops)
	loop := &watchLoop{cancel: cancel, status: WatchStatus{Repo: w.ProjectID, IntervalSeconds: int64(w.Interval / time.Second)}}
	s.watch.mu.Lock()
	if s.ops.Err() != nil { // shutting down: waitWatches may be waiting
		s.watch.mu.Unlock()
		cancel()
		return
	}
	if s.watch.loops == nil {
		s.watch.loops = map[int64]*watchLoop{}
	}
	// Replacing under the same lock: two starts at once leave one loop.
	if old := s.watch.loops[w.ProjectID]; old != nil {
		old.cancel()
	}
	s.watch.loops[w.ProjectID] = loop
	s.watch.wg.Add(1)
	s.watch.mu.Unlock()
	go func() {
		defer s.watch.wg.Done()
		s.runWatch(ctx, loop, w)
	}()
}

// waitWatches waits for every loop to end, once ops is cancelled. Taking
// the lock first means no loop starts after the wait begins.
func (s *supervisor) waitWatches() {
	s.watch.mu.Lock()
	s.watch.mu.Unlock() //nolint:staticcheck // a barrier, not a critical section
	s.watch.wg.Wait()
}

func (s *supervisor) stopWatch(project int64) {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	if loop := s.watch.loops[project]; loop != nil {
		loop.cancel()
		delete(s.watch.loops, project)
	}
}

// runWatch polls until ctx ends: at once, then every interval, backing off
// after failures and waiting out an exhausted rate limit.
func (s *supervisor) runWatch(ctx context.Context, loop *watchLoop, w store.GitHubWatch) {
	failures := 0
	for {
		r, err := s.pollRepo(ctx, w.ProjectID)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, store.ErrNotFound) { // the repository was removed
			s.watch.mu.Lock()
			if s.watch.loops[w.ProjectID] == loop {
				delete(s.watch.loops, w.ProjectID)
			}
			s.watch.mu.Unlock()
			return
		}
		now := time.Now()
		if err != nil {
			failures++
			log.Printf("github poll of repo %d: %v", w.ProjectID, err)
		} else {
			failures = 0
		}
		var resume time.Time
		if r.ResumeAt != nil {
			resume = *r.ResumeAt
		}
		wait := nextPoll(w.Interval, failures, resume, now)
		next := now.Add(wait)
		s.watch.mu.Lock()
		loop.status.LastPoll, loop.status.NextPoll, loop.status.LastEvents = &now, &next, r.Events
		loop.status.LastError = ""
		if err != nil {
			loop.status.LastError = err.Error()
		} else if r.RateLimited {
			loop.status.LastError = "skipped: the GitHub rate limit is nearly used up"
		}
		s.watch.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// nextPoll is how long to wait before the next poll: the interval, doubled
// for each consecutive failure up to an hour, and at least until a rate
// limit resets.
func nextPoll(interval time.Duration, failures int, resumeAt, now time.Time) time.Duration {
	wait := interval
	for i := 0; i < failures && wait < maxPollBackoff; i++ {
		wait *= 2
	}
	wait = min(wait, max(maxPollBackoff, interval))
	if until := resumeAt.Sub(now); until > wait {
		wait = until
	}
	return wait
}

// pollRepo reads the pull requests of the repository's active tasks and
// records what changed since the last poll. It only reads from GitHub.
func (s *supervisor) pollRepo(ctx context.Context, id int64) (PollResult, error) {
	s.watch.pollMu.Lock()
	defer s.watch.pollMu.Unlock()
	r := PollResult{Repo: id}
	project, err := s.store.Project(id)
	if err != nil {
		return r, err
	}
	repo, err := s.githubReady(project.Root)
	if err != nil {
		return r, err
	}
	limits, err := s.gh().RateLimit(ctx, repo.Host)
	switch {
	case github.IsRateLimited(err):
		return r, err
	case err == nil:
		for _, q := range []github.Quota{limits.GraphQL, limits.Core} {
			if q.Limit > 0 && q.Remaining < rateReserve {
				r.RateLimited = true
				if r.ResumeAt == nil || q.Reset.After(*r.ResumeAt) {
					reset := q.Reset
					r.ResumeAt = &reset
				}
			}
		}
		if r.RateLimited {
			return r, nil
		}
	}
	// Any other failure to read the limits (a server without them) is no
	// reason not to poll: a limited request fails and backs off.
	tasks, err := s.store.Tasks()
	if err != nil {
		return r, err
	}
	for _, t := range tasks {
		if t.ProjectID != id || t.State != "active" || t.ArchivedAt != nil {
			continue
		}
		branch, ok, err := s.taskBranch(t.ID)
		if err != nil {
			return r, err
		}
		if !ok {
			continue
		}
		read, events, err := s.pollTask(ctx, repo, t.ID, branch)
		r.Events += events
		if read {
			r.PullsRead++
		}
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

var loginRule = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}(\[bot\])?$`)

func login(a github.Author) string {
	if loginRule.MatchString(a.Login) {
		return "@" + a.Login
	}
	return "someone"
}

// pollTask records the changes to the pull request whose head is branch:
// a newly found pull request, its state, review decision and checks, and
// comments and reviews not seen before, by their GitHub ids. A pull request
// seen for the first time is recorded as found, without replaying its
// history.
func (s *supervisor) pollTask(ctx context.Context, repo github.Repo, task int64, branch string) (bool, int, error) {
	pr, found, err := s.gh().PullRequestForBranch(ctx, repo, branch)
	if err != nil || !found || pr.IsCrossRepository { // a fork's same-named branch is not the task's
		return false, 0, err
	}
	seen, err := s.store.GitHubSeen(task)
	if err != nil {
		return false, 0, err
	}
	update := map[string]string{}
	var events []store.GitHubEvent
	add := func(kind, url, format string, args ...any) {
		events = append(events, store.GitHubEvent{Kind: kind, URL: url, Summary: fmt.Sprintf(format, args...)})
	}
	number := strconv.Itoa(pr.Number)
	first := seen["pr"] != number
	if first {
		for k := range seen {
			update[k] = "" // another pull request's
		}
		seen = map[string]string{}
		update["pr"] = number
		add("pr", pr.URL, "pull request #%d found (%s)", pr.Number, strings.ToLower(pr.State))
	} else if pr.State != "OPEN" && seen["state"] == pr.State {
		return false, 0, nil // closed or merged, and already recorded as such
	}
	act, err := s.gh().Activity(ctx, repo, pr.Number)
	if err != nil {
		return false, 0, err
	}
	if seen["state"] != act.State {
		if !first {
			add("state", act.URL, "pull request #%d is now %s", pr.Number, strings.ToLower(act.State))
		}
		update["state"] = act.State
	}
	decision := cmp(act.ReviewDecision, "NONE")
	if seen["review"] != decision {
		if !first && decision != "NONE" {
			add("review", act.URL, "pull request #%d review decision: %s", pr.Number, strings.ToLower(strings.ReplaceAll(decision, "_", " ")))
		}
		update["review"] = decision
	}
	if act.State == "OPEN" {
		checks, err := s.gh().PullRequestChecks(ctx, repo, pr.Number)
		if err != nil {
			return true, 0, err
		}
		var ci []CICheck
		failing := 0
		for _, c := range checks {
			ci = append(ci, CICheck{Name: c.Name, State: c.Bucket})
			if c.Bucket == "fail" || c.Bucket == "cancel" {
				failing++
			}
		}
		state, _ := overall(ci, true, branch)
		if seen["checks"] != state {
			if !first && state != "unknown" {
				if failing > 0 {
					add("checks", act.URL, "pull request #%d checks: %s (%d failing)", pr.Number, state, failing)
				} else {
					add("checks", act.URL, "pull request #%d checks: %s", pr.Number, state)
				}
			}
			update["checks"] = state
		}
	}
	for _, c := range act.Comments {
		if key := "item:" + c.ID; c.ID != "" && seen[key] == "" {
			update[key] = "1"
			if !first {
				add("comment", c.URL, "new comment by %s on pull request #%d", login(c.Author), pr.Number)
			}
		}
	}
	for _, r := range act.Reviews {
		if key := "item:" + r.ID; r.ID != "" && seen[key] == "" {
			update[key] = "1"
			if !first {
				add("comment", act.URL, "new review by %s on pull request #%d: %s", login(r.Author), pr.Number,
					strings.ToLower(strings.ReplaceAll(r.State, "_", " ")))
			}
		}
	}
	if len(events) > maxPollEvents {
		more := len(events) - (maxPollEvents - 1)
		events = append(events[:maxPollEvents-1], store.GitHubEvent{Kind: "comment", URL: act.URL,
			Summary: fmt.Sprintf("and %d more changes on pull request #%d", more, pr.Number)})
	}
	if len(update) == 0 && len(events) == 0 {
		return true, 0, nil
	}
	return true, len(events), s.store.RecordGitHubPoll(task, update, events, time.Now())
}

func (s *supervisor) githubEvents(p eventsParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	if p.Limit <= 0 || p.Limit > maxEventList {
		p.Limit = maxEventList
	}
	return s.store.GitHubEvents(p.Task, p.Limit)
}
