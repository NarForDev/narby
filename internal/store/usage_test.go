package store

import (
	"path/filepath"
	"testing"
)

func TestUsageKeepsSignInsApartAndNeverSumsCost(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	_, taskID := newTask(t, s)
	session, err := s.Session(taskID, "claude", now)
	must(t, err)
	turn, err := s.StartTurn(session.ID, "hi", now)
	must(t, err)
	for _, data := range []string{
		`{"auth":"none","input_tokens":100,"cached_input_tokens":80,"output_tokens":10,"session_cost_usd":0.5}`,
		`{"auth":"none","input_tokens":50,"cached_input_tokens":40,"output_tokens":5,"session_cost_usd":0.75}`,
		`{"auth":"ANTHROPIC_API_KEY","input_tokens":7,"output_tokens":1}`,
		`{"truncated":true}`, // counted as a turn with no tokens, under no sign-in
	} {
		_, err := s.AddEvent(session.ID, turn, "usage", []byte(data), now)
		must(t, err)
	}
	_, err = s.AddEvent(session.ID, turn, "message", []byte(`{"text":"input_tokens"}`), now)
	must(t, err)

	rows, err := s.Usage(taskID)
	must(t, err)
	if len(rows) != 3 || rows[2].Auth != "" || rows[2].InputTokens != 0 {
		t.Fatalf("rows: %+v", rows)
	}
	sub, key := rows[0], rows[1]
	if sub.Auth != "none" || sub.Provider != "claude" || sub.Turns != 2 || sub.InputTokens != 150 || sub.CachedInputTokens != 120 ||
		sub.OutputTokens != 15 || sub.SessionCostUSD == nil || *sub.SessionCostUSD != 0.75 {
		t.Fatalf("subscription row: %+v", sub)
	}
	if key.Auth != "ANTHROPIC_API_KEY" || key.Turns != 1 || key.InputTokens != 7 || key.SessionCostUSD != nil {
		t.Fatalf("API key row: %+v", key)
	}
	if all, err := s.Usage(0); err != nil || len(all) != 3 {
		t.Fatalf("all tasks: %+v %v", all, err)
	}
	if other, err := s.Usage(taskID + 1); err != nil || len(other) != 0 {
		t.Fatalf("other task: %+v %v", other, err)
	}
}
