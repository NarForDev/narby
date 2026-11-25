package agent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
)

// ReadOnlyOpener is a provider that can start its agent for a turn that may
// only read: Codex in its read-only sandbox, Claude Code in plan mode,
// Ollama with only its reading tools. Every approval such a turn asks for is
// refused by Review, so nothing the agent cannot do unasked is done.
type ReadOnlyOpener interface {
	OpenReadOnly(ctx context.Context, cwd string, h Handler) (Run, error)
}

func (p codexProvider) OpenReadOnly(ctx context.Context, cwd string, h Handler) (Run, error) {
	return openReview(p.Open(ctx, cwd, h))
}

func (p claudeProvider) OpenReadOnly(ctx context.Context, cwd string, h Handler) (Run, error) {
	return openReview(p.Open(ctx, cwd, h))
}

func (p ollamaProvider) OpenReadOnly(ctx context.Context, cwd string, h Handler) (Run, error) {
	return openReview(p.Open(ctx, cwd, h))
}

// openReview marks a just-opened run as a review: read-only through the same
// controls as a plan-mode turn (see TurnOptions.readOnly), without the
// worktree's instruction files or a personality profile.
func openReview(run Run, err error) (Run, error) {
	if err != nil {
		return nil, err
	}
	run.(optionsRun).setOptions(TurnOptions{review: true})
	return run, nil
}

// ReviewResult is how a read-only review turn ended and what the agent said.
type ReviewResult struct {
	State string // "completed", "failed" or "interrupted"
	Error string
	Text  string // the agent's messages, in order
}

// Review runs prompt once through p in cwd, read-only, in a new conversation
// that is not the task's chat. progress, if set, is told what the agent
// does (commands, tool calls, refused approvals) as it happens. A
// conversation the provider keeps itself (Ollama's history) is forgotten
// afterwards. It ends early, as interrupted, when ctx ends.
func Review(ctx context.Context, p Provider, cwd, prompt string, settings Settings, progress func(string)) ReviewResult {
	ro, ok := p.(ReadOnlyOpener)
	if !ok {
		return ReviewResult{State: "failed", Error: fmt.Sprintf("%s cannot run a read-only review", p.Name())}
	}
	if progress == nil {
		progress = func(string) {}
	}
	h := &reviewHandler{progress: progress, done: make(chan struct{})}
	run, err := ro.OpenReadOnly(ctx, cwd, h)
	if err != nil {
		return ReviewResult{State: "failed", Error: fmt.Sprintf("start %s: %v", p.Name(), err)}
	}
	defer func() {
		run.Close()
		if f, ok := p.(Forgetter); ok {
			if thread := h.threadID(); thread != "" {
				if err := f.Forget(thread); err != nil {
					log.Printf("forget review conversation %s: %v", thread, err)
				}
			}
		}
	}()
	if _, err := run.Begin(ctx, "", prompt, settings); err != nil {
		h.Done("failed", err.Error())
	}
	select {
	case <-h.done:
	case <-ctx.Done():
		h.Done("interrupted", "the review was stopped")
	}
	return h.result()
}

// reviewHandler collects a review turn's messages. It records nothing and
// refuses every approval.
type reviewHandler struct {
	progress func(string)
	done     chan struct{}

	mu       sync.Mutex
	ended    bool
	state    string
	err      string
	messages []string
	thread   string
}

func (h *reviewHandler) Event(typ string, data any) {
	m, _ := data.(map[string]string)
	switch typ {
	case "message":
		h.mu.Lock()
		if !h.ended {
			h.messages = append(h.messages, m["text"])
		}
		h.mu.Unlock()
	case "command.started":
		h.progress("command: " + m["command"])
	case "item":
		h.progress(strings.TrimSpace(m["item_type"] + " " + m["detail"]))
	case "notice":
		h.progress(m["text"])
	case "error":
		h.progress("error: " + m["message"])
	}
}

func (h *reviewHandler) Delta(string, string) {}

func (h *reviewHandler) StepDelta(string, string, string) {}

func (h *reviewHandler) Thread(id string) {
	h.mu.Lock()
	h.thread = id
	h.mu.Unlock()
}

func (h *reviewHandler) threadID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.thread
}

// Approval refuses: a review may not do anything that needs permission.
func (h *reviewHandler) Approval(_ string, r ApprovalRequest) bool {
	h.progress(fmt.Sprintf("refused %s: %s", strings.ReplaceAll(r.Kind, "_", " "), r.Detail))
	return false
}

func (h *reviewHandler) Resolved(string) {}

func (h *reviewHandler) Done(state, message string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ended {
		return
	}
	h.ended, h.state, h.err = true, state, message
	close(h.done)
}

func (h *reviewHandler) result() ReviewResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := ReviewResult{State: h.state, Error: h.err, Text: strings.TrimSpace(strings.Join(h.messages, "\n\n"))}
	if r.State == "completed" && r.Text == "" {
		r.State, r.Error = "failed", "the agent finished without saying anything"
	}
	return r
}

// errReadOnly is what a read-only Ollama turn's model gets for a tool that
// changes something.
var errReadOnly = errors.New("this is a read-only review: only read_file and list_dir are available")
