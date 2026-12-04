package agent

// Usage is the payload of a turn's "usage" event: the tokens the provider
// reported for that turn, recorded just before the turn ends. Token counts
// are normalized across providers: InputTokens counts every input token the
// model read, CachedInputTokens the part of them read from the prompt cache.
type Usage struct {
	// Auth is how the provider said this turn was authenticated, as it
	// reports it: Codex's account type ("chatgpt", "apiKey", ...) or Claude
	// Code's apiKeySource ("none", "ANTHROPIC_API_KEY", ...), or "local" for
	// Ollama, which Narby calls without signing in. Empty when the provider
	// did not say.
	Auth string `json:"auth,omitempty"`
	// Plan is the ChatGPT plan Codex reported, if any.
	Plan              string `json:"plan,omitempty"`
	InputTokens       int64  `json:"input_tokens"`
	CachedInputTokens int64  `json:"cached_input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	// SessionCostUSD is Claude Code's own estimate of the conversation's
	// cost so far (total_cost_usd), not this turn's, and not a bill.
	SessionCostUSD *float64 `json:"session_cost_usd,omitempty"`
}
