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

// MergeState is what decides whether a pull request can merge, as GitHub
// reports it. GitHub, not Narby, enforces branch protection and permissions.
type MergeState struct {
	Number            int    `json:"number"`
	URL               string `json:"url"`
	State             string `json:"state"` // OPEN, CLOSED or MERGED
	IsDraft           bool   `json:"isDraft"`
	Mergeable         string `json:"mergeable"`        // MERGEABLE, CONFLICTING or UNKNOWN
	MergeStateStatus  string `json:"mergeStateStatus"` // CLEAN, BLOCKED, BEHIND, DIRTY, UNSTABLE, ...
	ReviewDecision    string `json:"reviewDecision"`   // APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED or ""
	HeadRefName       string `json:"headRefName"`
	HeadRefOid        string `json:"headRefOid"`
	BaseRefName       string `json:"baseRefName"`
	IsCrossRepository bool   `json:"isCrossRepository"` // the head branch is in a fork
	HeadOwner         Author `json:"headRepositoryOwner"`
}

// MergeState reads pull request number's merge state in repo.
func (c Client) MergeState(ctx context.Context, repo Repo, number int) (MergeState, error) {
	var m MergeState
	err := c.RunJSON(ctx, repo, &m, "pr", "view", strconv.Itoa(number), "--json",
		"number,url,state,isDraft,mergeable,mergeStateStatus,reviewDecision,headRefName,headRefOid,baseRefName,isCrossRepository,headRepositoryOwner")
	return m, err
}

// MergeMethods are the methods gh pr merge takes.
var MergeMethods = []string{"merge", "squash", "rebase"}

// Merge asks GitHub to merge pull request number with method, only if its
// head is still headOid. With auto, GitHub merges once its requirements are
// met. It never passes --admin, so branch protection and permissions apply.
// With --repo given, gh deletes only the remote branch for deleteBranch,
// never a local one.
func (c Client) Merge(ctx context.Context, repo Repo, number int, method, headOid string, auto, deleteBranch bool) ([]byte, error) {
	args := []string{"pr", "merge", strconv.Itoa(number), "--" + method, "--match-head-commit", headOid}
	if auto {
		args = append(args, "--auto")
	}
	if deleteBranch {
		args = append(args, "--delete-branch")
	}
	return c.Run(ctx, repo, nil, args...)
}

// EditBase changes pull request number's base branch.
func (c Client) EditBase(ctx context.Context, repo Repo, number int, base string) error {
	_, err := c.Run(ctx, repo, nil, "pr", "edit", strconv.Itoa(number), "--base", base)
	return err
}

// Activity is what the poller reads of a pull request. Comment and review
// bodies are not read: only who wrote what, and when.
type Activity struct {
	Number         int    `json:"number"`
	URL            string `json:"url"`
	State          string `json:"state"`
	ReviewDecision string `json:"reviewDecision"`
	Comments       []struct {
		ID        string    `json:"id"`
		Author    Author    `json:"author"`
		URL       string    `json:"url"`
		CreatedAt time.Time `json:"createdAt"`
	} `json:"comments"`
	Reviews []struct {
		ID          string    `json:"id"`
		Author      Author    `json:"author"`
		State       string    `json:"state"` // APPROVED, CHANGES_REQUESTED, COMMENTED, ...
		SubmittedAt time.Time `json:"submittedAt"`
	} `json:"reviews"`
}

// Author is a comment's or review's author.
type Author struct {
	Login string `json:"login"`
}

// Activity reads pull request number's state, review decision, comments and
// reviews.
func (c Client) Activity(ctx context.Context, repo Repo, number int) (Activity, error) {
	var a Activity
	err := c.RunJSON(ctx, repo, &a, "pr", "view", strconv.Itoa(number), "--json", "number,url,state,reviewDecision,comments,reviews")
	return a, err
}

// RateLimit is how much of the GitHub API the signed-in account has left.
// gh pull request commands use the GraphQL API.
type RateLimit struct {
	Core    Quota `json:"core"`
	GraphQL Quota `json:"graphql"`
}

// Quota is one rate-limit window.
type Quota struct {
	Limit     int       `json:"limit"`
	Remaining int       `json:"remaining"`
	Reset     time.Time `json:"reset"`
}

// RateLimit asks GitHub for the account's rate limits on host. The request
// does not count against them.
func (c Client) RateLimit(ctx context.Context, host string) (RateLimit, error) {
	if host == "" {
		host = "github.com"
	}
	out, err := c.run(ctx, nil, "api", "--hostname", host, "rate_limit")
	if err != nil {
		return RateLimit{}, err
	}
	type quota struct {
		Limit     int   `json:"limit"`
		Remaining int   `json:"remaining"`
		Reset     int64 `json:"reset"` // Unix seconds
	}
	var body struct {
		Resources struct {
			Core    quota `json:"core"`
			GraphQL quota `json:"graphql"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		return RateLimit{}, fmt.Errorf("gh api rate_limit: unexpected output: %w", err)
	}
	conv := func(q quota) Quota {
		return Quota{Limit: q.Limit, Remaining: q.Remaining, Reset: time.Unix(q.Reset, 0)}
	}
	return RateLimit{Core: conv(body.Resources.Core), GraphQL: conv(body.Resources.GraphQL)}, nil
}

// IsRateLimited reports whether err is gh saying the API rate limit, primary
// or secondary, was hit.
func IsRateLimited(err error) bool {
	var e *Error
	if !errors.As(err, &e) {
		return false
	}
	msg := strings.ToLower(e.Stderr)
	return strings.Contains(msg, "rate limit") || strings.Contains(msg, "submitted too quickly")
}
