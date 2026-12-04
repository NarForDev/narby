package supervisor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

const (
	maxCommentBody  = 8 << 10
	maxCommentLines = 500      // lines one comment may cover
	maxCommentText  = 32 << 10 // bytes of those lines
	maxQuotedLines  = 20       // lines of each comment quoted to the agent
	commentRevBase  = "base"   // the rev naming the task's base commit
	commentWorktree = ""       // the rev naming the working tree
)

const commentsHeadline = "Review comments on your changes. Each quotes the lines it is about, from the revision it names. " +
	"Address each one, then say briefly what you changed for it."

// commentSendMu keeps two sends from sending the same comments.
var commentSendMu sync.Mutex

type commentAddParams struct {
	Task  int64  `json:"task"`
	Path  string `json:"path"` // relative to the worktree
	Start int    `json:"line_start"`
	End   int    `json:"line_end"` // 0 for Start
	// Rev is the revision the lines are from: "" for the working tree,
	// "base" for the task's base commit, or any commit.
	Rev  string `json:"rev"`
	Body string `json:"body"`
}

type commentListParams struct {
	Task    int64 `json:"task"`
	Pending bool  `json:"pending"` // only comments not yet sent
}

type commentSendParams struct {
	Task int64   `json:"task"`
	IDs  []int64 `json:"ids"` // empty for every pending comment
}

// CommentView is a comment and whether its lines are still what the
// worktree has now. Outdated comments show the worktree's current lines.
type CommentView struct {
	store.Comment
	Outdated bool   `json:"outdated"`
	Reason   string `json:"reason,omitempty"` // why it is outdated
	Current  string `json:"current,omitempty"`
}

// CommentsSent are the comments sent to the agent in one message, and the
// turn it started or the message queued behind a running turn.
type CommentsSent struct {
	Sent []int64 `json:"sent"`
	TurnStart
}

func (s *supervisor) commentHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"comment.add":    with(s.addComment),
		"comment.list":   with(s.listComments),
		"comment.remove": with(s.removeComment),
		"comment.send":   with(s.sendComments),
	}
}

// commentPath is p as a clean slash-separated path inside the worktree, or
// an error. It refuses paths into .git, out of the worktree, and on Windows
// with a colon (alternate data streams).
func commentPath(p string) (string, error) {
	p = strings.TrimPrefix(strings.ReplaceAll(p, `\`, "/"), "./")
	bad := p == "" || strings.HasPrefix(p, "/") || strings.ContainsFunc(p, unicode.IsControl) ||
		(runtime.GOOS == "windows" && strings.Contains(p, ":"))
	for _, part := range strings.Split(p, "/") {
		bad = bad || part == "" || part == "." || part == ".." || strings.EqualFold(strings.TrimRight(part, ". "), ".git")
	}
	if bad {
		return "", badRequest("%q is not a file path inside the worktree", p)
	}
	return p, nil
}

// fileLines splits text into lines without their line endings.
func fileLines(data []byte) []string {
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

func (s *supervisor) addComment(p commentAddParams) (any, error) {
	body := strings.TrimSpace(p.Body)
	if body == "" || len(body) > maxCommentBody || strings.ContainsRune(body, 0) {
		return nil, badRequest("a comment must be 1 to %d bytes, without NUL", maxCommentBody)
	}
	path, err := commentPath(p.Path)
	if err != nil {
		return nil, err
	}
	if p.End == 0 {
		p.End = p.Start
	}
	if p.Start < 1 || p.End < p.Start || p.End-p.Start >= maxCommentLines {
		return nil, badRequest("lines must be a line number or a range of at most %d lines, counted from 1", maxCommentLines)
	}
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	c := store.Comment{TaskID: p.Task, Path: path, Start: p.Start, End: p.End, Body: body, CreatedAt: time.Now()}
	var data []byte
	where := "in the worktree"
	switch p.Rev {
	case commentWorktree:
		c.Worktree = true
		if c.Commit, err = s.commit(w.Path, "HEAD"); err == nil {
			data, c.Blob, err = git.WorktreeFile(s.ops, w.Path, path)
		}
	default:
		rev := p.Rev
		if rev == commentRevBase {
			rev = w.BaseCommit
		}
		if c.Commit, err = s.commit(w.Path, rev); err == nil {
			where = "at " + c.Commit[:min(len(c.Commit), 12)]
			data, c.Blob, err = git.CommitFile(s.ops, w.Path, c.Commit, path)
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ipc.Errorf("not_found", "task %d has no file %s %s", p.Task, path, where)
	}
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, badRequest("%s is not a text file", path)
	}
	lines := fileLines(data)
	if p.End > len(lines) {
		return nil, badRequest("%s has %d lines %s", path, len(lines), where)
	}
	c.Lines = strings.Join(lines[p.Start-1:p.End], "\n")
	if len(c.Lines) > maxCommentText {
		return nil, badRequest("the lines are longer than %d bytes; comment on fewer", maxCommentText)
	}
	if c, err = s.store.AddComment(c); err != nil {
		return nil, translate(err)
	}
	views, err := s.commentViews(w.Path, []store.Comment{c})
	if err != nil {
		return nil, err
	}
	return views[0], nil
}

// commentViews compares each comment's lines with the worktree's.
func (s *supervisor) commentViews(dir string, comments []store.Comment) ([]CommentView, error) {
	type file struct {
		lines []string
		err   error
	}
	files := map[string]file{}
	views := make([]CommentView, len(comments))
	for i, c := range comments {
		views[i] = CommentView{Comment: c}
		f, ok := files[c.Path]
		if !ok {
			data, _, err := git.WorktreeFile(s.ops, dir, c.Path)
			f = file{fileLines(data), err}
			files[c.Path] = f
		}
		switch {
		case errors.Is(f.err, fs.ErrNotExist):
			views[i].Outdated, views[i].Reason = true, "the file is gone from the worktree"
		case f.err != nil:
			return nil, f.err
		case c.End > len(f.lines):
			views[i].Outdated, views[i].Reason = true, fmt.Sprintf("the file now has %d lines", len(f.lines))
		default:
			if current := strings.Join(f.lines[c.Start-1:c.End], "\n"); current != c.Lines {
				views[i].Outdated, views[i].Reason, views[i].Current = true, "the lines have changed in the worktree", current
			}
		}
	}
	return views, nil
}

func (s *supervisor) listComments(p commentListParams) (any, error) {
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	comments, err := s.store.Comments(p.Task, p.Pending)
	if err != nil {
		return nil, err
	}
	return s.commentViews(w.Path, comments)
}

func (s *supervisor) removeComment(p idParams) (any, error) {
	c, err := s.store.Comment(p.ID)
	if err != nil {
		return nil, fmt.Errorf("comment %d: %w", p.ID, err)
	}
	if err := s.store.RemoveComment(p.ID); err != nil {
		return nil, fmt.Errorf("comment %d: %w", p.ID, err)
	}
	return c, nil
}

// sendComments sends the task's pending comments (or those chosen) to its
// agent as one message: a new turn, or queued behind the running one.
func (s *supervisor) sendComments(p commentSendParams) (any, error) {
	commentSendMu.Lock()
	defer commentSendMu.Unlock()
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	pending, err := s.store.Comments(p.Task, true)
	if err != nil {
		return nil, err
	}
	chosen := pending
	if len(p.IDs) > 0 {
		byID := map[int64]store.Comment{}
		for _, c := range pending {
			byID[c.ID] = c
		}
		chosen = nil
		for _, id := range p.IDs {
			c, ok := byID[id]
			if !ok {
				return nil, ipc.Errorf("not_found", "task %d has no unsent comment %d", p.Task, id)
			}
			if slices.ContainsFunc(chosen, func(o store.Comment) bool { return o.ID == id }) {
				continue // named twice: sent once
			}
			chosen = append(chosen, c)
		}
	}
	if len(chosen) == 0 {
		return nil, ipc.Errorf("conflict", "task %d has no unsent comments; add one with `narby comment add`", p.Task)
	}
	views, err := s.commentViews(w.Path, chosen)
	if err != nil {
		return nil, err
	}
	text := commentsPrompt(views)
	if len(text) > maxPrompt {
		return nil, badRequest("the comments are longer than one message (%d bytes); send fewer at a time by id", maxPrompt)
	}
	started, err := s.startTurn(turnStartParams{Task: p.Task, Text: text, Queue: true})
	if err != nil {
		return nil, err
	}
	sent := CommentsSent{TurnStart: started.(TurnStart)}
	for _, c := range chosen {
		sent.Sent = append(sent.Sent, c.ID)
	}
	if err := s.store.MarkCommentsSent(sent.Sent, time.Now()); err != nil {
		return nil, fmt.Errorf("the comments were sent, but recording that failed: %w", err)
	}
	return sent, nil
}

// commentsPrompt is the message that gives the agent the comments, each
// with its file, lines and revision.
func commentsPrompt(views []CommentView) string {
	var b strings.Builder
	b.WriteString(commentsHeadline)
	for i, v := range views {
		lines := fmt.Sprintf("line %d", v.Start)
		if v.End > v.Start {
			lines = fmt.Sprintf("lines %d-%d", v.Start, v.End)
		}
		rev := "commit " + v.Commit
		if v.Worktree {
			rev = "the working tree on top of commit " + v.Commit + " (uncommitted changes included)"
		}
		fmt.Fprintf(&b, "\n\nComment %d: %s, %s, as of %s (file blob %s):\n", i+1, v.Path, lines, rev, v.Blob)
		quoted := strings.Split(v.Lines, "\n")
		for _, l := range quoted[:min(len(quoted), maxQuotedLines)] {
			b.WriteString("    | " + l + "\n")
		}
		if n := len(quoted) - maxQuotedLines; n > 0 {
			fmt.Fprintf(&b, "    | … %d more lines\n", n)
		}
		b.WriteString(v.Body + "\n")
		if v.Outdated {
			b.WriteString("(Outdated: " + v.Reason + " since this comment was written; check whether it still applies.)\n")
		}
	}
	return b.String()
}
