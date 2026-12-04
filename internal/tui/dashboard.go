package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// details is the dashboard part of a task's home row: provider, branch,
// last activity and check status, from data the refresh already has.
func (a *app) details(t supervisor.TaskView, now time.Time) string {
	var parts []string
	at, _ := a.attentionOf(t.ID)
	if at.Provider != "" {
		parts = append(parts, faint.Render(transcript.Clean(at.Provider)))
	}
	if t.Workspace != nil && t.Workspace.Branch != "" {
		parts = append(parts, faint.Render(transcript.Clean(t.Workspace.Branch)))
	}
	active := at.ActiveAt
	if active.IsZero() {
		active = t.UpdatedAt
	}
	if !active.IsZero() {
		parts = append(parts, faint.Render(ago(now.Sub(active))))
	}
	failed, total := len(at.FailedChecks), len(at.FailedChecks)+at.PassedChecks
	switch {
	case failed > 0:
		parts = append(parts, red.Render(fmt.Sprintf("✗ %d/%d checks", total-failed, total)))
	case total > 0:
		parts = append(parts, green.Render(fmt.Sprintf("✓ %d/%d checks", total, total)))
	}
	return strings.Join(parts, faint.Render(" · "))
}

// ago is a short, rounded-down age: "now", "5m ago", "3h ago", "2d ago".
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	}
}
