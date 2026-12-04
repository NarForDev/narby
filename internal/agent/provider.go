package agent

import (
	"context"
	"fmt"
	"regexp"

	"github.com/NarForDev/narby/internal/store"
)

// Provider runs turns for one kind of agent, such as Codex.
type Provider interface {
	// Name is recorded with the task's session.
	Name() string
	// Open starts the agent for one turn in cwd. What happens during the
	// turn is reported to h until h.Done is called.
	Open(ctx context.Context, cwd string, h Handler) (Run, error)
	// Models lists the models the provider can run now, as the provider
	// reports them. It returns errors.ErrUnsupported if it cannot tell.
	Models(ctx context.Context) ([]Model, error)
}

// Settings choose how a task's turns run; "" leaves the provider's default.
type Settings = store.Settings

// SettingsChecker is a provider that can refuse settings itself, for
// providers that cannot list their models.
type SettingsChecker interface {
	CheckSettings(Settings) error
}

// SettingsNormalizer is a provider with more than one name for a setting,
// such as Ollama's "llama3" for "llama3:latest". NormalizeSettings returns
// the settings with each value in the form the provider lists, so they are
// checked and stored that way.
type SettingsNormalizer interface {
	NormalizeSettings(Settings) Settings
}

// Forgetter is a provider that keeps a conversation's data itself. Forget
// deletes what it keeps for thread once the conversation is deleted; a
// thread it does not know is not an error.
type Forgetter interface {
	Forget(thread string) error
}

// Forker is a provider that copies conversations itself (a native fork):
// every Run it opens implements ForkRun.
type Forker interface {
	NativeFork() bool
}

// ForkRun is a Run that can begin its turn on a copy of an earlier
// conversation. BeginFork is Begin on a new thread copied from thread from,
// which is left unchanged; the copy's id is reported through Handler.Thread.
// It fails rather than continue without the earlier conversation.
type ForkRun interface {
	BeginFork(ctx context.Context, from, prompt string, settings Settings) (turnID string, err error)
}

var (
	modelName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,199}$`)
	settingName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
)

// CheckNames refuses settings that are not plain names. Settings reach
// command lines (on Windows through cmd.exe, which Go does not escape for),
// so this applies to every provider whatever else it accepts.
func CheckNames(s Settings) error {
	if s.Model != "" && !modelName.MatchString(s.Model) {
		return fmt.Errorf("%q is not a model name: use up to 200 letters, digits and . _ : / [ ] -", s.Model)
	}
	for _, kv := range [][2]string{{"effort", s.Effort}, {"personality", s.Personality}} {
		if kv[1] != "" && !settingName.MatchString(kv[1]) {
			return fmt.Errorf("%q is not a valid %s: use up to 32 lowercase letters, digits, _ and -", kv[1], kv[0])
		}
	}
	return nil
}

// Model is one model a provider offers, with the settings it accepts.
type Model struct {
	ID            string   `json:"id"`   // what Settings.Model names
	Name          string   `json:"name"` // for people; may equal ID
	Default       bool     `json:"default,omitempty"`
	Efforts       []string `json:"efforts,omitempty"` // reasoning efforts it accepts; none if it has no such setting
	DefaultEffort string   `json:"default_effort,omitempty"`
	Personalities []string `json:"personalities,omitempty"`
}

// Run is an agent started for one turn.
type Run interface {
	// Begin starts the turn with prompt, continuing the conversation thread
	// if it is not "". The provider applies settings or, if it cannot, fails
	// rather than silently ignoring one. It returns the provider's id for
	// the turn once the agent has accepted it.
	Begin(ctx context.Context, thread, prompt string, settings Settings) (turnID string, err error)
	// Steer adds text to the running turn.
	Steer(ctx context.Context, text string) error
	// Interrupt asks the agent to end the turn; it then reports Done.
	Interrupt(ctx context.Context) error
	// Answer replies to the approval request with key: "accept", "decline"
	// or "cancel". It is called with the session locked, so it must not call
	// the Handler itself.
	Answer(key, decision string) error
	// Close stops the agent and everything it started.
	Close()
}

// ApprovalRequest is something the agent asks the user to allow.
type ApprovalRequest struct {
	Kind   string // "command" or "file_change"
	Detail string // the command, or the files changed
	Cwd    string
	Reason string
	Diff   string // for a file change
}

// Handler receives what happens during a turn. Its methods may be called from
// any goroutine and must not block on the agent.
type Handler interface {
	// Event records an event and shows it to followers.
	Event(typ string, data any)
	// Delta shows more text of message itemID without recording it.
	Delta(itemID, text string)
	// StepDelta shows more of item itemID while it is in progress, without
	// recording it: typ is "reasoning.delta" or "output.delta".
	StepDelta(typ, itemID, text string)
	// Thread records the conversation's id, to continue it next turn.
	Thread(id string)
	// Approval records a request the agent waits on, answered later through
	// Run.Answer(key). It reports false if the turn has ended.
	Approval(key string, r ApprovalRequest) bool
	// Resolved withdraws the request with key: the agent no longer waits.
	Resolved(key string)
	// Done ends the turn: "completed", "interrupted" or "failed".
	Done(state, message string)
}
