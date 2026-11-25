package codex

import (
	"context"
	"encoding/json"
	"errors"
)

// Policy is how much a thread may do without asking.
type Policy struct {
	// Sandbox is "workspace-write" (edit inside Cwd) or "read-only".
	Sandbox string
	// Approval is "on-request" (the agent asks to leave the sandbox) or
	// "untrusted" (asks before almost every command).
	Approval string
	// Developer is added to Codex's developer instructions; "" adds none.
	// It is always sent, so a resumed thread keeps no earlier turn's.
	Developer string
}

type threadStartParams struct {
	Cwd                   string `json:"cwd"`
	Sandbox               string `json:"sandbox"`
	ApprovalPolicy        string `json:"approvalPolicy"`
	DeveloperInstructions string `json:"developerInstructions"`
}

type threadResumeParams struct {
	ThreadID              string `json:"threadId"`
	Cwd                   string `json:"cwd"`
	Sandbox               string `json:"sandbox"`
	ApprovalPolicy        string `json:"approvalPolicy"`
	DeveloperInstructions string `json:"developerInstructions"`
}

type threadResponse struct {
	Thread struct {
		ID string `json:"id"`
	} `json:"thread"`
}

// StartThread starts a conversation in cwd and returns its id.
func (s *Server) StartThread(ctx context.Context, cwd string, p Policy) (string, error) {
	var r threadResponse
	err := s.Call(ctx, "thread/start", threadStartParams{Cwd: cwd, Sandbox: p.Sandbox, ApprovalPolicy: p.Approval,
		DeveloperInstructions: p.Developer}, &r)
	return r.Thread.ID, err
}

// ResumeThread loads an earlier conversation, which Codex keeps on disk.
func (s *Server) ResumeThread(ctx context.Context, id, cwd string, p Policy) error {
	return s.Call(ctx, "thread/resume", threadResumeParams{ThreadID: id, Cwd: cwd, Sandbox: p.Sandbox, ApprovalPolicy: p.Approval,
		DeveloperInstructions: p.Developer}, nil)
}

type threadForkParams struct {
	ThreadID              string `json:"threadId"`
	Cwd                   string `json:"cwd"`
	Sandbox               string `json:"sandbox"`
	ApprovalPolicy        string `json:"approvalPolicy"`
	DeveloperInstructions string `json:"developerInstructions"`
}

// ForkThread copies the earlier conversation id into a new one, which it
// loads and returns; id is left unchanged.
func (s *Server) ForkThread(ctx context.Context, id, cwd string, p Policy) (string, error) {
	var r threadResponse
	err := s.Call(ctx, "thread/fork", threadForkParams{ThreadID: id, Cwd: cwd, Sandbox: p.Sandbox, ApprovalPolicy: p.Approval,
		DeveloperInstructions: p.Developer}, &r)
	if err == nil && r.Thread.ID == "" {
		err = errors.New("codex returned no thread id")
	}
	return r.Thread.ID, err
}

type userInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type sandboxPolicy struct {
	Type          string `json:"type"`
	NetworkAccess bool   `json:"networkAccess"`
}

type turnStartParams struct {
	ThreadID       string        `json:"threadId"`
	Input          []userInput   `json:"input"`
	Cwd            string        `json:"cwd"`
	ApprovalPolicy string        `json:"approvalPolicy"`
	SandboxPolicy  sandboxPolicy `json:"sandboxPolicy"`
	Model          string        `json:"model,omitempty"`
	Effort         string        `json:"effort,omitempty"`
}

// TurnSettings override Codex's model and reasoning effort; "" leaves
// Codex's choice. Codex keeps an override for the thread's later turns.
type TurnSettings struct {
	Model  string
	Effort string
}

// Turn is one exchange: the user's input and the agent's work on it.
type Turn struct {
	ID     string     `json:"id"`
	Status string     `json:"status"` // inProgress, completed, interrupted or failed
	Error  *TurnError `json:"error"`
}

type TurnError struct {
	Message string `json:"message"`
}

type turnResponse struct {
	Turn Turn `json:"turn"`
}

// StartTurn sends text to the thread. Network access is always off.
func (s *Server) StartTurn(ctx context.Context, threadID, cwd, text string, p Policy, ts TurnSettings) (string, error) {
	sandbox := sandboxPolicy{Type: "workspaceWrite"}
	if p.Sandbox == "read-only" {
		sandbox.Type = "readOnly"
	}
	var r turnResponse
	err := s.Call(ctx, "turn/start", turnStartParams{
		ThreadID: threadID, Input: []userInput{{Type: "text", Text: text}}, Cwd: cwd,
		ApprovalPolicy: p.Approval, SandboxPolicy: sandbox, Model: ts.Model, Effort: ts.Effort,
	}, &r)
	return r.Turn.ID, err
}

type readinessResponse struct {
	Status string `json:"status"`
}

// SandboxReadiness reports whether Codex's Windows sandbox can be used:
// "ready", "notConfigured" or "updateRequired".
func (s *Server) SandboxReadiness(ctx context.Context) (string, error) {
	var r readinessResponse
	err := s.Call(ctx, "windowsSandbox/readiness", nil, &r)
	return r.Status, err
}

// Item is one step of a turn. Which fields are set depends on Type:
// agentMessage (Text), reasoning (Summary), commandExecution (Command, Cwd,
// Status, ExitCode, DurationMs, AggregatedOutput), fileChange (Changes,
// Status), webSearch (Query), mcpToolCall (Server, Tool, Status).
type Item struct {
	Type             string       `json:"type"`
	ID               string       `json:"id"`
	Text             string       `json:"text"`
	Summary          []string     `json:"summary"`
	Command          string       `json:"command"`
	Cwd              string       `json:"cwd"`
	Status           string       `json:"status"`
	ExitCode         *int         `json:"exitCode"`
	DurationMs       *int64       `json:"durationMs"`
	AggregatedOutput *string      `json:"aggregatedOutput"`
	Changes          []FileChange `json:"changes"`
	Query            string       `json:"query"`
	Server           string       `json:"server"`
	Tool             string       `json:"tool"`
}

// FileChange is one file in a fileChange item.
type FileChange struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
	Kind struct {
		Type string `json:"type"` // add, delete or update
	} `json:"kind"`
}

// ItemNotification is item/started or item/completed.
type ItemNotification struct {
	Item Item `json:"item"`
}

// Delta is item/agentMessage/delta, item/reasoning/summaryTextDelta or
// item/commandExecution/outputDelta: more text of an item.
type Delta struct {
	ItemID string `json:"itemId"`
	Delta  string `json:"delta"`
}

// SummaryPart is item/reasoning/summaryPartAdded: a reasoning summary's
// next part begins.
type SummaryPart struct {
	ItemID       string `json:"itemId"`
	SummaryIndex int    `json:"summaryIndex"`
}

// TurnNotification is turn/completed.
type TurnNotification struct {
	Turn Turn `json:"turn"`
}

// ErrorNotification reports a failed request to the model; WillRetry means
// the turn continues.
type ErrorNotification struct {
	Error     TurnError `json:"error"`
	WillRetry bool      `json:"willRetry"`
}

// RequestResolved is serverRequest/resolved: Codex no longer needs an answer.
type RequestResolved struct {
	RequestID json.RawMessage `json:"requestId"`
}

// CommandApproval is item/commandExecution/requestApproval.
type CommandApproval struct {
	ItemID  string `json:"itemId"`
	Command string `json:"command"`
	Cwd     string `json:"cwd"`
	Reason  string `json:"reason"`
}

// FileChangeApproval is item/fileChange/requestApproval. The changes come
// from the fileChange item with ItemID.
type FileChangeApproval struct {
	ItemID    string `json:"itemId"`
	Reason    string `json:"reason"`
	GrantRoot string `json:"grantRoot"`
}

// ApprovalDecision answers an approval request: "accept", "decline" (the
// agent continues without it) or "cancel" (the turn ends).
type ApprovalDecision struct {
	Decision string `json:"decision"`
}

type turnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

// Interrupt asks Codex to stop a running turn. The turn then completes with
// status "interrupted".
func (s *Server) Interrupt(ctx context.Context, threadID, turnID string) error {
	return s.Call(ctx, "turn/interrupt", turnInterruptParams{ThreadID: threadID, TurnID: turnID}, nil)
}

type turnSteerParams struct {
	ThreadID       string      `json:"threadId"`
	ExpectedTurnID string      `json:"expectedTurnId"`
	Input          []userInput `json:"input"`
}

// Steer adds text to a running turn. Codex refuses it if turnID is no longer
// the running turn.
func (s *Server) Steer(ctx context.Context, threadID, turnID, text string) error {
	return s.Call(ctx, "turn/steer", turnSteerParams{ThreadID: threadID, ExpectedTurnID: turnID, Input: []userInput{{Type: "text", Text: text}}}, nil)
}
