package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PullRequest is what Suki reads of a pull request. Title and Body are
// written by whoever opened it: untrusted text.
type PullRequest struct {
	Number            int    `json:"number"`
	Title             string `json:"title"`
	Body              string `json:"body"`
	URL               string `json:"url"`
	State             string `json:"state"` // OPEN, CLOSED or MERGED
	HeadRefName       string `json:"headRefName"`
	HeadRefOid        string `json:"headRefOid"`
	BaseRefName       string `json:"baseRefName"`
	IsCrossRepository bool   `json:"isCrossRepository"` // the head branch is in a fork
}

const pullFields = "number,title,body,url,state,headRefName,headRefOid,baseRefName,isCrossRepository"

// PullRequest reads pull request number in repo.
func (c Client) PullRequest(ctx context.Context, repo Repo, number int) (PullRequest, error) {
	var pr PullRequest
	err := c.RunJSON(ctx, repo, &pr, "pr", "view", strconv.Itoa(number), "--json", pullFields)
	return pr, err
}

// PullRequestForBranch finds the most recent pull request, in any state,
// whose head is branch in repo itself.
func (c Client) PullRequestForBranch(ctx context.Context, repo Repo, branch string) (PullRequest, bool, error) {
	var prs []PullRequest
	if err := c.RunJSON(ctx, repo, &prs, "pr", "list", "--head", branch, "--state", "all", "--limit", "1", "--json", pullFields); err != nil {
		return PullRequest{}, false, err
	}
	if len(prs) == 0 {
		return PullRequest{}, false, nil
	}
	return prs[0], true, nil
}

// Issue is what Suki reads of an issue. Title and Body are untrusted text.
type Issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"url"`
	State  string `json:"state"` // OPEN or CLOSED
}

// Issue reads issue number in repo.
func (c Client) Issue(ctx context.Context, repo Repo, number int) (Issue, error) {
	var issue Issue
	err := c.RunJSON(ctx, repo, &issue, "issue", "view", strconv.Itoa(number), "--json", "number,title,body,url,state")
	return issue, err
}

// Check is one check on a pull request, as `gh pr checks` reports it.
type Check struct {
	Name        string    `json:"name"`
	Workflow    string    `json:"workflow"`
	State       string    `json:"state"`  // GitHub's state, such as SUCCESS or IN_PROGRESS
	Bucket      string    `json:"bucket"` // pass, fail, pending, skipping or cancel
	Link        string    `json:"link"`
	StartedAt   time.Time `json:"startedAt"`
	CompletedAt time.Time `json:"completedAt"`
}

// PullRequestChecks lists the checks on pull request number's head commit.
// A pull request without checks has none, not an error.
func (c Client) PullRequestChecks(ctx context.Context, repo Repo, number int) ([]Check, error) {
	args := []string{"pr", "checks", strconv.Itoa(number), "--json", "name,workflow,state,bucket,link,startedAt,completedAt"}
	out, err := c.Run(ctx, repo, nil, args...)
	var ghErr *Error
	if errors.As(err, &ghErr) {
		switch {
		case ghErr.ExitCode == 8: // checks pending: the output is still complete
			err = nil
		case strings.Contains(ghErr.Stderr, "no checks reported"):
			return []Check{}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	checks := []Check{}
	if err := json.Unmarshal(out, &checks); err != nil {
		return nil, fmt.Errorf("gh %s: unexpected output: %w", strings.Join(args, " "), err)
	}
	return checks, nil
}

// WorkflowRun is one GitHub Actions run, as `gh run list` reports it.
type WorkflowRun struct {
	ID         int64     `json:"databaseId"`
	Workflow   string    `json:"workflowName"`
	Status     string    `json:"status"`     // queued, in_progress, completed, ...
	Conclusion string    `json:"conclusion"` // success, failure, cancelled, skipped, ... once completed
	HeadSHA    string    `json:"headSha"`
	Event      string    `json:"event"`
	URL        string    `json:"url"`
	CreatedAt  time.Time `json:"createdAt"`
}

// Runs lists up to limit recent workflow runs for commit on branch, newest first.
func (c Client) Runs(ctx context.Context, repo Repo, branch, commit string, limit int) ([]WorkflowRun, error) {
	var runs []WorkflowRun
	err := c.RunJSON(ctx, repo, &runs, "run", "list", "--branch", branch, "--commit", commit, "--limit", strconv.Itoa(limit),
		"--json", "databaseId,workflowName,status,conclusion,headSha,event,url,createdAt")
	if runs == nil {
		runs = []WorkflowRun{}
	}
	return runs, err
}
