package codex

import "context"

// TokenUsage is a token count. Codex follows OpenAI's convention: InputTokens
// includes CachedInputTokens, and OutputTokens includes ReasoningOutputTokens.
type TokenUsage struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
	TotalTokens           int64 `json:"totalTokens"`
}

// Sub is u minus v, field by field.
func (u TokenUsage) Sub(v TokenUsage) TokenUsage {
	return TokenUsage{
		InputTokens: u.InputTokens - v.InputTokens, CachedInputTokens: u.CachedInputTokens - v.CachedInputTokens,
		OutputTokens: u.OutputTokens - v.OutputTokens, ReasoningOutputTokens: u.ReasoningOutputTokens - v.ReasoningOutputTokens,
		TotalTokens: u.TotalTokens - v.TotalTokens,
	}
}

// TokenUsageNotification is thread/tokenUsage/updated: Last is the latest
// model request's usage, Total the thread's so far.
type TokenUsageNotification struct {
	ThreadID   string `json:"threadId"`
	TurnID     string `json:"turnId"`
	TokenUsage struct {
		Last  TokenUsage `json:"last"`
		Total TokenUsage `json:"total"`
	} `json:"tokenUsage"`
}

// RateLimitWindow is one quota window. ResetsAt is Unix seconds.
type RateLimitWindow struct {
	UsedPercent        int    `json:"usedPercent"`
	WindowDurationMins *int64 `json:"windowDurationMins"`
	ResetsAt           *int64 `json:"resetsAt"`
}

// RateLimitSnapshot is one metered limit and its windows.
type RateLimitSnapshot struct {
	LimitID   *string          `json:"limitId"`
	LimitName *string          `json:"limitName"`
	Primary   *RateLimitWindow `json:"primary"`
	Secondary *RateLimitWindow `json:"secondary"`
}

// RateLimits is the reply to account/rateLimits/read. ByLimitID, when
// set, holds every limit; RateLimits is the older single-limit view.
type RateLimits struct {
	RateLimits RateLimitSnapshot            `json:"rateLimits"`
	ByLimitID  map[string]RateLimitSnapshot `json:"rateLimitsByLimitId"`
}

// RateLimits reads the signed-in ChatGPT account's usage limits.
func (s *Server) RateLimits(ctx context.Context) (RateLimits, error) {
	var r RateLimits
	err := s.Call(ctx, "account/rateLimits/read", nil, &r)
	return r, err
}

// LoginWithAPIKey hands an OpenAI API key to Codex, which stores it; Narby
// keeps no copy. Codex does not check the key until it is used.
func (s *Server) LoginWithAPIKey(ctx context.Context, key string) error {
	return s.Call(ctx, "account/login/start", loginAccountParams{Type: "apiKey", APIKey: key}, nil)
}
