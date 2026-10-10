package store

import (
	"encoding/json"
	"time"
)

// UsageSummary adds up a task's "usage" events with one provider and one
// way of signing in, so subscription and API-key use stay apart.
type UsageSummary struct {
	TaskID            int64  `json:"task_id"`
	TaskTitle         string `json:"task_title"`
	Provider          string `json:"provider"`
	Auth              string `json:"auth"` // as the provider reported it; "" if it did not
	Plan              string `json:"plan,omitempty"`
	Turns             int    `json:"turns"` // turns that reported usage
	InputTokens       int64  `json:"input_tokens"`
	CachedInputTokens int64  `json:"cached_input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	// SessionCostUSD is the latest cost estimate the provider reported for
	// the whole conversation (Claude Code only). It is never summed.
	SessionCostUSD *float64  `json:"session_cost_usd,omitempty"`
	LastAt         time.Time `json:"last_at"`
}

// Usage summarizes the usage events of one task, or of every task if taskID
// is 0, ordered by task.
func (s *Store) Usage(taskID int64) ([]UsageSummary, error) {
	query := `SELECT t.id, t.title, s.provider, e.data, e.at
		FROM events e JOIN sessions s ON s.id = e.session_id JOIN tasks t ON t.id = s.task_id
		WHERE e.type = 'usage'`
	var args []any
	if taskID != 0 {
		query += ` AND t.id = ?`
		args = append(args, taskID)
	}
	rows, err := s.db.Query(query+` ORDER BY t.id, e.seq`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type key struct {
		task                 int64
		provider, auth, plan string
	}
	out := []UsageSummary{}
	index := map[key]int{}
	for rows.Next() {
		var id, at int64
		var title, provider, data string
		if err := rows.Scan(&id, &title, &provider, &data, &at); err != nil {
			return nil, err
		}
		var u struct {
			Auth              string   `json:"auth"`
			Plan              string   `json:"plan"`
			InputTokens       int64    `json:"input_tokens"`
			CachedInputTokens int64    `json:"cached_input_tokens"`
			OutputTokens      int64    `json:"output_tokens"`
			SessionCostUSD    *float64 `json:"session_cost_usd"`
		}
		if json.Unmarshal([]byte(data), &u) != nil {
			continue
		}
		k := key{id, provider, u.Auth, u.Plan}
		i, ok := index[k]
		if !ok {
			i = len(out)
			index[k] = i
			out = append(out, UsageSummary{TaskID: id, TaskTitle: title, Provider: provider, Auth: u.Auth, Plan: u.Plan})
		}
		sum := &out[i]
		sum.Turns++
		sum.InputTokens += u.InputTokens
		sum.CachedInputTokens += u.CachedInputTokens
		sum.OutputTokens += u.OutputTokens
		if u.SessionCostUSD != nil {
			sum.SessionCostUSD = u.SessionCostUSD
		}
		sum.LastAt = time.UnixMilli(at)
	}
	return out, rows.Err()
}
