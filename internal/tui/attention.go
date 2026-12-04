package tui

import (
	"fmt"
	"strings"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/transcript"
)

// alert is one entry in the attention queue: a task that needs the user.
type alert struct {
	task int64
	mark string // ? waiting on the user, ✗ failed, ! GitHub changes, ✓ ready for review
	kind transcript.Kind
	text string
}

// alerts is the attention queue for tasks that are not done, most urgent
// kind first: approvals waiting, failed turns, failing checks, pull request
// changes that GitHub polling recorded, then turns that ended since the
// user last opened the task.
func (a *app) alerts() []alert {
	var approvals, failed, checks, github, ready []alert
	for _, t := range a.tasks {
		if t.State == "done" {
			continue
		}
		if n := a.waiting(t.ID); n == 1 {
			approvals = append(approvals, alert{t.ID, "?", transcript.Warn, "1 approval waiting"})
		} else if n > 1 {
			approvals = append(approvals, alert{t.ID, "?", transcript.Warn, fmt.Sprintf("%d approvals waiting", n)})
		}
		at, ok := a.attentionOf(t.ID)
		if !ok {
			continue
		}
		if a.unseen(t.ID) {
			switch at.TurnState {
			case "completed":
				ready = append(ready, alert{t.ID, "✓", transcript.Good, "turn completed, ready for review"})
			case "failed", "lost":
				text := "turn " + at.TurnState
				if at.TurnError != "" {
					text += ": " + transcript.Clean(at.TurnError)
				}
				failed = append(failed, alert{t.ID, "✗", transcript.Bad, text})
			}
		}
		if len(at.FailedChecks) > 0 {
			checks = append(checks, alert{t.ID, "✗", transcript.Bad, "checks failing: " + transcript.Clean(strings.Join(at.FailedChecks, ", "))})
		}
		if at.GitHubUnseen > 0 {
			github = append(github, alert{t.ID, "!", transcript.Warn, fmt.Sprintf("GitHub (%d): %s", at.GitHubUnseen, transcript.Clean(at.GitHubLatest))})
		}
	}
	return append(append(append(append(approvals, failed...), checks...), github...), ready...)
}

func (a *app) attentionOf(task int64) (store.Attention, bool) {
	for _, at := range a.attention {
		if at.TaskID == task {
			return at, true
		}
	}
	return store.Attention{}, false
}

// unseen reports whether the task's latest turn ended after the user last
// opened the task. Interrupted turns were stopped by someone, so need no
// attention.
func (a *app) unseen(task int64) bool {
	at, ok := a.attentionOf(task)
	return ok && at.TurnID > at.SeenTurn && at.TurnState != "running" && at.TurnState != "interrupted"
}

// alertLine is an alert as plain text, for a home row or "/attention".
func (a *app) alertLine(al alert) string {
	title := ""
	if t, ok := a.task(al.task); ok {
		title = transcript.Clean(t.Title)
	}
	return fmt.Sprintf("%s #%-3d %s  %s", al.mark, al.task, title, al.text)
}
