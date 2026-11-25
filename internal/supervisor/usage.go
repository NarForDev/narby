package supervisor

import (
	"encoding/json"
	"fmt"
	"os"
)

type usageParams struct {
	Task int64 `json:"task"` // 0 for every task
}

func (s *supervisor) usageHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"usage":         with(s.usage),
		"claude.status": func(json.RawMessage) (any, error) { return claudeStatus(), nil },
	}
}

func (s *supervisor) usage(p usageParams) (any, error) {
	if p.Task != 0 {
		if _, err := s.store.Task(p.Task); err != nil {
			return nil, translate(fmt.Errorf("task %d: %w", p.Task, err))
		}
	}
	return s.store.Usage(p.Task)
}

// ClaudeStatus says which credentials in the supervisor's environment, which
// Claude Code turns inherit, would take precedence over a Claude Code login.
// It reports only whether each variable is set, never a value, and does not
// check that a key works.
type ClaudeStatus struct {
	APIKeySet        bool `json:"anthropic_api_key_set"`
	AuthTokenSet     bool `json:"anthropic_auth_token_set"`
	CloudProviderSet bool `json:"cloud_provider_set"` // CLAUDE_CODE_USE_BEDROCK, _VERTEX or _FOUNDRY
}

func claudeStatus() ClaudeStatus {
	set := func(name string) bool { return os.Getenv(name) != "" }
	return ClaudeStatus{
		APIKeySet:        set("ANTHROPIC_API_KEY"),
		AuthTokenSet:     set("ANTHROPIC_AUTH_TOKEN"),
		CloudProviderSet: set("CLAUDE_CODE_USE_BEDROCK") || set("CLAUDE_CODE_USE_VERTEX") || set("CLAUDE_CODE_USE_FOUNDRY"),
	}
}
