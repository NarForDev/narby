package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// API runs `gh api` against host. gh api takes no --repo, so the
// repository must be named in the endpoint or the query's variables. stdin,
// if not nil, is gh's standard input (for --input -).
func (c Client) API(ctx context.Context, host string, stdin io.Reader, args ...string) ([]byte, error) {
	if host == "" {
		host = "github.com"
	}
	for _, a := range args {
		if a == "--" {
			return nil, errors.New(`gh: arguments must not contain "--"`)
		}
	}
	return c.run(ctx, stdin, append([]string{"api", "--hostname", host}, args...)...)
}

// CreatePullRequest opens a pull request from head to base in repo and
// returns its number and URL. The body goes to gh on standard input, never
// as an argument.
func (c Client) CreatePullRequest(ctx context.Context, repo Repo, head, base, title, body string, draft bool) (int, string, error) {
	args := []string{"pr", "create", "--head=" + head, "--base=" + base, "--title=" + title, "--body-file", "-"}
	if draft {
		args = append(args, "--draft")
	}
	out, err := c.Run(ctx, repo, strings.NewReader(body), args...)
	if err != nil {
		return 0, "", err
	}
	url := lastLine(out)
	number, err := PullNumber(url)
	if err != nil {
		return 0, "", fmt.Errorf("gh pr create: unexpected output %q", url)
	}
	return number, url, nil
}

// PullNumber reads the number from a pull request's URL.
func PullNumber(url string) (int, error) {
	_, after, ok := strings.Cut(url, "/pull/")
	n, err := strconv.Atoi(strings.TrimRight(after, "/"))
	if !ok || err != nil || n <= 0 {
		return 0, fmt.Errorf("not a pull request URL: %q", url)
	}
	return n, nil
}

func lastLine(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Comment is a comment on a pull request's conversation or in a review
// thread. Author and Body are untrusted text.
type Comment struct {
	ID        int64     `json:"id"`
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
}

// Review is a submitted review. State is APPROVED, CHANGES_REQUESTED,
// COMMENTED or DISMISSED.
type Review struct {
	ID          int64     `json:"id"`
	Author      string    `json:"author"`
	Body        string    `json:"body"`
	State       string    `json:"state"`
	URL         string    `json:"url"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// ReviewThread is a thread of review comments on a line of the diff.
type ReviewThread struct {
	Resolved bool      `json:"resolved"`
	Outdated bool      `json:"outdated"` // the line has changed since
	Path     string    `json:"path"`
	Line     int       `json:"line,omitempty"`
	Comments []Comment `json:"comments"`
}

// Feedback is a pull request's conversation comments, reviews and review
// threads: the most recent 50 of each, and the first 20 comments of a thread.
type Feedback struct {
	Number   int            `json:"number"`
	URL      string         `json:"url"`
	Comments []Comment      `json:"comments"`
	Reviews  []Review       `json:"reviews"`
	Threads  []ReviewThread `json:"threads"`
}

const feedbackQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      number url
      comments(last: 50) { nodes { databaseId author { login } body url createdAt } }
      reviews(last: 50) { nodes { databaseId author { login } body state url submittedAt } }
      reviewThreads(last: 50) { nodes { isResolved isOutdated path line
        comments(first: 20) { nodes { databaseId author { login } body url createdAt } } } }
    }
  }
}`

type gqlComment struct {
	DatabaseID int64                   `json:"databaseId"`
	Author     *struct{ Login string } `json:"author"` // null for a deleted account
	Body       string                  `json:"body"`
	URL        string                  `json:"url"`
	CreatedAt  time.Time               `json:"createdAt"`
}

func (g gqlComment) comment() Comment {
	return Comment{ID: g.DatabaseID, Author: login(g.Author), Body: g.Body, URL: g.URL, CreatedAt: g.CreatedAt}
}

func login(a *struct{ Login string }) string {
	if a == nil {
		return "ghost"
	}
	return a.Login
}

// PullRequestFeedback reads pull request number's comments, reviews and
// review threads in one GraphQL request.
func (c Client) PullRequestFeedback(ctx context.Context, repo Repo, number int) (Feedback, error) {
	out, err := c.API(ctx, repo.Host, nil, "graphql", "-f", "query="+feedbackQuery,
		"-f", "owner="+repo.Owner, "-f", "name="+repo.Name, "-F", "number="+strconv.Itoa(number))
	if err != nil {
		return Feedback{}, err
	}
	var resp struct {
		Data struct {
			Repository struct {
				PullRequest *struct {
					Number   int    `json:"number"`
					URL      string `json:"url"`
					Comments struct {
						Nodes []gqlComment `json:"nodes"`
					} `json:"comments"`
					Reviews struct {
						Nodes []struct {
							gqlComment
							State       string    `json:"state"`
							SubmittedAt time.Time `json:"submittedAt"`
						} `json:"nodes"`
					} `json:"reviews"`
					ReviewThreads struct {
						Nodes []struct {
							IsResolved bool   `json:"isResolved"`
							IsOutdated bool   `json:"isOutdated"`
							Path       string `json:"path"`
							Line       int    `json:"line"`
							Comments   struct {
								Nodes []gqlComment `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return Feedback{}, fmt.Errorf("gh api graphql: unexpected output: %w", err)
	}
	pr := resp.Data.Repository.PullRequest
	if pr == nil {
		return Feedback{}, fmt.Errorf("gh api graphql: pull request #%d not found in %s", number, repo)
	}
	f := Feedback{Number: pr.Number, URL: pr.URL, Comments: []Comment{}, Reviews: []Review{}, Threads: []ReviewThread{}}
	for _, n := range pr.Comments.Nodes {
		f.Comments = append(f.Comments, n.comment())
	}
	for _, n := range pr.Reviews.Nodes {
		f.Reviews = append(f.Reviews, Review{ID: n.DatabaseID, Author: login(n.Author), Body: n.Body, State: n.State, URL: n.URL, SubmittedAt: n.SubmittedAt})
	}
	for _, n := range pr.ReviewThreads.Nodes {
		t := ReviewThread{Resolved: n.IsResolved, Outdated: n.IsOutdated, Path: n.Path, Line: n.Line, Comments: []Comment{}}
		for _, c := range n.Comments.Nodes {
			t.Comments = append(t.Comments, c.comment())
		}
		f.Threads = append(f.Threads, t)
	}
	return f, nil
}

// ReplyToReviewComment replies in the review thread that comment id starts,
// on pull request number. The body goes to gh on standard input.
func (c Client) ReplyToReviewComment(ctx context.Context, repo Repo, number int, id int64, body string) (string, error) {
	input, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return "", err
	}
	endpoint := fmt.Sprintf("repos/%s/%s/pulls/%d/comments/%d/replies", repo.Owner, repo.Name, number, id)
	out, err := c.API(ctx, repo.Host, bytes.NewReader(input), "--method", "POST", endpoint, "--input", "-")
	if err != nil {
		return "", err
	}
	var reply struct {
		URL string `json:"html_url"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return "", fmt.Errorf("gh api %s: unexpected output: %w", endpoint, err)
	}
	return reply.URL, nil
}

// CommentOnPullRequest adds a comment to pull request number's
// conversation. The body goes to gh on standard input.
func (c Client) CommentOnPullRequest(ctx context.Context, repo Repo, number int, body string) (string, error) {
	out, err := c.Run(ctx, repo, strings.NewReader(body), "pr", "comment", strconv.Itoa(number), "--body-file", "-")
	if err != nil {
		return "", err
	}
	return lastLine(out), nil
}

// FailedLog returns the log of the failed steps of workflow run id.
func (c Client) FailedLog(ctx context.Context, repo Repo, id int64) (string, error) {
	out, err := c.Run(ctx, repo, nil, "run", "view", strconv.FormatInt(id, 10), "--log-failed")
	return string(out), err
}
