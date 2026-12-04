package agent

import (
	"testing"

	"github.com/NarForDev/narby/internal/codex"
)

func tokenReport(turn string, last, total int64) codex.TokenUsageNotification {
	var n codex.TokenUsageNotification
	n.TurnID = turn
	n.TokenUsage.Last = codex.TokenUsage{InputTokens: last}
	n.TokenUsage.Total = codex.TokenUsage{InputTokens: total}
	return n
}

func TestCodexUsageCountsOnlyThisTurnEvenBeforeItsIDIsKnown(t *testing.T) {
	r := &codexRun{}
	// Before turn/start returns: a late report from the previous turn, and
	// this turn's first request.
	r.addUsage(tokenReport("previous", 5000, 5000))
	r.addUsage(tokenReport("t2", 1000, 6000))
	r.mu.Lock()
	r.setTurnLocked("thread", "t2")
	r.mu.Unlock()
	r.addUsage(tokenReport("previous", 1, 99999))
	r.addUsage(tokenReport("t2", 5000, 11000))
	u, ok := r.usage()
	if !ok || u.InputTokens != 6000 {
		t.Fatalf("usage %+v %v; want 6000 input tokens", u, ok)
	}

	other := &codexRun{}
	other.addUsage(tokenReport("previous", 5, 5))
	other.mu.Lock()
	other.setTurnLocked("thread", "t3")
	other.mu.Unlock()
	if u, ok := other.usage(); ok {
		t.Fatalf("another turn's report counted: %+v", u)
	}
}
