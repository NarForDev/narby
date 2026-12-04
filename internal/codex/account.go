package codex

import (
	"context"
	"encoding/json"
)

// Account is the signed-in Codex account. Codex keeps the credentials; Narby
// only ever sees this description.
type Account struct {
	Type     string `json:"type"` // apiKey, chatgpt or amazonBedrock
	Email    string `json:"email,omitempty"`
	PlanType string `json:"planType,omitempty"`
}

// AccountStatus is the reply to account/read.
type AccountStatus struct {
	Account            *Account `json:"account"`
	RequiresOpenAIAuth bool     `json:"requiresOpenaiAuth"`
}

type getAccountParams struct {
	RefreshToken bool `json:"refreshToken"`
}

// Account reads the signed-in account without refreshing its token.
func (s *Server) Account(ctx context.Context) (AccountStatus, error) {
	var status AccountStatus
	err := s.Call(ctx, "account/read", getAccountParams{}, &status)
	return status, err
}

type loginAccountParams struct {
	Type   string `json:"type"`
	APIKey string `json:"apiKey,omitempty"` // only for type apiKey
}

// Login is a started sign-in: open AuthURL in a browser (chatgpt), or enter
// UserCode at VerificationURL (chatgptDeviceCode).
type Login struct {
	Type            string `json:"type"`
	LoginID         string `json:"loginId"`
	AuthURL         string `json:"authUrl,omitempty"`
	VerificationURL string `json:"verificationUrl,omitempty"`
	UserCode        string `json:"userCode,omitempty"`
}

// StartLogin starts a ChatGPT sign-in. Its outcome arrives later as an
// account/login/completed notification; see ParseLoginCompleted.
func (s *Server) StartLogin(ctx context.Context, deviceCode bool) (Login, error) {
	params := loginAccountParams{Type: "chatgpt"}
	if deviceCode {
		params.Type = "chatgptDeviceCode"
	}
	var login Login
	err := s.Call(ctx, "account/login/start", params, &login)
	return login, err
}

// Logout signs Codex out; Codex deletes its stored credentials.
func (s *Server) Logout(ctx context.Context) error {
	return s.Call(ctx, "account/logout", nil, nil)
}

// LoginCompleted is the account/login/completed notification.
type LoginCompleted struct {
	LoginID string `json:"loginId"`
	Success bool   `json:"success"`
	Error   string `json:"error"`
}

// ParseLoginCompleted reports whether n is a completed sign-in, and its outcome.
func ParseLoginCompleted(n Notification) (LoginCompleted, bool) {
	var done LoginCompleted
	if n.Method != "account/login/completed" || json.Unmarshal(n.Params, &done) != nil {
		return done, false
	}
	return done, true
}
