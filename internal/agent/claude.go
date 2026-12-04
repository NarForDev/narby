package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NarForDev/narby/internal/claude"
)

// Claude runs each turn in its own `claude -p`, started with command
// (claude.DefaultCommand if nil). The conversation continues across turns
// through Claude Code's session, which it keeps on disk.
func Claude(command []string) Provider { return claudeProvider{command: command} }

type claudeProvider struct{ command []string }

func (claudeProvider) Name() string { return "claude" }

// Models is unknown: Claude Code has no command that lists the models an
// account may use, so any model name is passed on as --model for Claude Code
// to accept or refuse.
func (claudeProvider) Models(context.Context) ([]Model, error) { return nil, errors.ErrUnsupported }

// claudeSession is a Claude Code session id, a UUID. Only such ids are
// stored or passed to --resume, since they reach a command line.
var claudeSession = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

// claudeEfforts are the levels Claude Code documents for --effort; which of
// them a model accepts depends on the model.
var claudeEfforts = []string{"low", "medium", "high", "xhigh", "max"}

// CheckSettings refuses what Claude Code cannot take, since it cannot list
// its models: native personalities, and efforts it does not document.
func (claudeProvider) CheckSettings(s Settings) error { return checkClaudeSettings(s) }

// checkClaudeSettings is also checked as each turn begins, in case settings
// were stored before they were checked.
func checkClaudeSettings(s Settings) error {
	if err := CheckNames(s); err != nil {
		return err
	}
	if s.Personality != "" {
		return errors.New("claude does not offer personalities; add a personality profile with `narby personality add` or clear the personality setting")
	}
	if s.Effort != "" && !slices.Contains(claudeEfforts, s.Effort) {
		return fmt.Errorf("claude effort must be one of %s, not %q", strings.Join(claudeEfforts, ", "), s.Effort)
	}
	return nil
}

func (p claudeProvider) Open(_ context.Context, cwd string, h Handler) (Run, error) {
	return &claudeRun{command: p.command, cwd: cwd, h: h,
		tools: map[string]claude.Block{}, declined: map[string]bool{}, waiting: map[string]chan string{}}, nil
}

// claudeRun never calls the Handler while holding mu: Answer takes mu with
// the session locked.
type claudeRun struct {
	command []string
	cwd     string
	h       Handler

	mu        sync.Mutex
	proc      *claude.Process
	closed    bool
	prompt    string
	resume    string                  // the session being continued, if any
	fork      bool                    // continue a copy of resume in a new session
	settings  Settings                // the turn's model and effort
	opts      TurnOptions             // set before Begin
	system    string                  // added to Claude Code's system prompt
	started   bool                    // Claude Code reported its session
	keySource string                  // its apiKeySource, as reported
	message   string                  // id of the message being streamed
	tools     map[string]claude.Block // tool_use id -> the call
	declined  map[string]bool         // tool_use ids the user refused
	waiting   map[string]chan string  // approval key -> the user's decision
	next      int
}

func (claudeProvider) takesTurnOptions() {}

func (r *claudeRun) setOptions(o TurnOptions) {
	r.mu.Lock()
	r.opts = o
	r.mu.Unlock()
}

// claudeInstructionFiles are the project instruction files Claude Code
// loads from a directory.
var claudeInstructionFiles = [][]string{{"CLAUDE.md"}, {".claude/CLAUDE.md"}}

// claudeNotes explain what Claude Code loads beside the files Narby adds.
var claudeNotes = []string{
	"Claude Code loads your own ~/.claude/CLAUDE.md itself.",
	"Narby starts Claude Code with only your user settings, so hooks and MCP servers in the worktree cannot run; " +
		"that also keeps it from loading the worktree's CLAUDE.md files, so Narby adds them to its system prompt (32 KiB at most).",
	"CLAUDE.local.md, @imports inside these files and CLAUDE.md files in subdirectories are not loaded.",
}

// Instructions reports the project instruction files Narby adds to Claude
// Code's system prompt in cwd.
func (claudeProvider) Instructions(cwd, base string) (Instructions, error) {
	files, _, err := findInstructions(cwd, base, claudeInstructionFiles, "narby", false)
	return Instructions{Provider: "claude", Files: files, Notes: claudeNotes}, err
}

func (r *claudeRun) Begin(_ context.Context, thread, prompt string, settings Settings) (string, error) {
	r.mu.Lock()
	opts := r.opts
	r.mu.Unlock()
	native := settings
	if opts.Personality != "" {
		native.Personality = "" // a profile, added to the system prompt
	}
	if err := checkClaudeSettings(native); err != nil {
		return "", err
	}
	if thread != "" && !claudeSession.MatchString(thread) {
		return "", fmt.Errorf("the stored Claude Code session %q is not a session id; start a new chat with `narby chat new`", thread)
	}
	var repo string
	if !opts.review { // a review does not trust the worktree's instructions
		files, texts, err := findInstructions(r.cwd, opts.Base, claudeInstructionFiles, "narby", true)
		if err != nil {
			return "", fmt.Errorf("read the repository's instructions: %w", err)
		}
		noticeInstructions(r.h, files)
		repo = instructionPrompt(files, texts)
	}
	r.mu.Lock()
	r.prompt, r.resume, r.settings = prompt, thread, settings
	var memory string
	if opts.Memory != nil {
		memory = memoryPrompt
	}
	r.system = joinInstructions(memory, repo, opts.Brief, opts.Personality)
	r.mu.Unlock()
	return "", r.start()
}

// claudeTools are Narby's tools for this turn, served by Narby's MCP server.
func (r *claudeRun) claudeTools() []claude.Tool {
	if r.opts.Memory == nil {
		return nil
	}
	tools := make([]claude.Tool, len(memoryTools))
	for i, t := range memoryTools {
		name := t.Function.Name
		tools[i] = claude.Tool{Name: name, Description: t.Function.Description, InputSchema: t.Function.Parameters,
			Call: func(_ context.Context, args json.RawMessage) string {
				var in toolArgs
				if len(args) > 0 && json.Unmarshal(args, &in) != nil {
					return "error: the arguments of " + name + " are not valid"
				}
				arg := in.Text
				if name == "recall" {
					arg = in.Query
				}
				return callMemory(r.h, r.opts.Memory, name, arg)
			}}
	}
	return tools
}

// BeginFork resumes the session from with --fork-session, which continues
// a copy in a new session that Claude Code reports at its start.
func (r *claudeRun) BeginFork(ctx context.Context, from, prompt string, settings Settings) (string, error) {
	if from == "" {
		return "", errors.New("no conversation to copy")
	}
	r.mu.Lock()
	r.fork = true
	r.mu.Unlock()
	return r.Begin(ctx, from, prompt, settings)
}

// NativeFork reports that Claude Code copies sessions itself.
func (claudeProvider) NativeFork() bool { return true }

// start runs Claude Code and sends it the prompt.
func (r *claudeRun) start() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errors.New("the turn was stopped")
	}
	opts := claude.Options{Command: r.command, Cwd: r.cwd, Resume: r.resume, Fork: r.fork,
		Model: r.settings.Model, Effort: r.settings.Effort, Message: r.onMessage, Approve: r.approve,
		AppendSystemPrompt: r.system, Tools: r.claudeTools()}
	if r.opts.readOnly() {
		opts.PermissionMode = "plan" // Claude Code's read-only mode
	}
	p, err := claude.Start(opts)
	if err != nil {
		r.mu.Unlock()
		return fmt.Errorf("start claude: %w", err)
	}
	r.proc, r.started = p, false
	prompt := r.prompt
	r.mu.Unlock()
	go r.wait(p)
	if err := p.Send(prompt); err != nil {
		return fmt.Errorf("send the prompt to claude: %w", err)
	}
	return nil
}

// wait ends the turn when Claude Code exits before reporting a result. If it
// reported that the earlier conversation no longer exists, it starts a new
// one instead, unless it was to be copied: a fork fails rather than lose it.
// Any other early exit, such as a rejected flag, keeps the conversation for
// the next turn.
func (r *claudeRun) wait(p *claude.Process) {
	<-p.Done()
	r.mu.Lock()
	lost := p.Err() != nil && strings.Contains(p.Err().Error(), "No conversation found")
	retry := lost && !r.closed && !r.started && r.resume != "" && !r.fork && r.proc == p
	if retry {
		r.resume = ""
	}
	r.mu.Unlock()
	if retry {
		r.h.Thread("")
		r.h.Event("notice", map[string]string{"text": fmt.Sprintf("Could not resume the earlier conversation (%v); starting a new one.", p.Err())})
		if err := r.start(); err != nil {
			r.h.Done("failed", err.Error())
		}
		return
	}
	r.h.Done("failed", fmt.Sprintf("claude stopped: %v", p.Err()))
}

func (r *claudeRun) onMessage(m claude.Message) {
	if m.Parent != nil && *m.Parent != "" {
		return // a subagent's work; its tool calls show as the parent's
	}
	switch m.Type {
	case "system":
		if m.Subtype != "init" {
			return
		}
		if !claudeSession.MatchString(m.SessionID) {
			// Never stored or passed back to --resume.
			r.h.Done("failed", "Claude Code reported a session id that is not a UUID")
			return
		}
		r.mu.Lock()
		r.started = true
		r.keySource = m.APIKeySource
		changed := m.SessionID != r.resume
		r.mu.Unlock()
		if changed {
			r.h.Thread(m.SessionID)
		}
	case "stream_event":
		e := m.Event
		switch {
		case e == nil:
		case e.Type == "message_start" && e.Message != nil:
			r.mu.Lock()
			r.message = e.Message.ID
			r.mu.Unlock()
		case e.Type == "content_block_delta" && e.Delta != nil:
			r.mu.Lock()
			id := r.message
			r.mu.Unlock()
			switch e.Delta.Type {
			case "text_delta":
				r.h.Delta(id, e.Delta.Text)
			case "thinking_delta":
				if e.Delta.Thinking != "" {
					r.h.StepDelta("reasoning.delta", id, e.Delta.Thinking)
				}
			}
		}
	case "assistant":
		for _, b := range m.Message.Blocks() {
			r.assistant(m.Message.ID, b)
		}
	case "user":
		for _, b := range m.Message.Blocks() {
			if b.Type == "tool_result" {
				r.toolResult(b)
			}
		}
	case "rate_limit_event":
		if l := m.RateLimit; l != nil && l.Status != "allowed" {
			r.h.Event("notice", map[string]string{"text": rateLimitText(*l)})
		}
	case "result":
		if m.Usage != nil || m.TotalCostUSD != nil {
			r.mu.Lock()
			u := Usage{Auth: r.keySource, SessionCostUSD: m.TotalCostUSD}
			r.mu.Unlock()
			if t := m.Usage; t != nil {
				u.InputTokens = t.InputTokens + t.CacheReadInputTokens + t.CacheCreationInputTokens
				u.CachedInputTokens, u.OutputTokens = t.CacheReadInputTokens, t.OutputTokens
			}
			r.h.Event("usage", u)
		}
		if !m.IsError && m.Subtype == "success" {
			r.h.Done("completed", "")
			return
		}
		message := m.Result
		if message == "" {
			message = strings.Join(m.Errors, "; ")
		}
		if message == "" {
			message = m.Subtype
		}
		r.h.Done("failed", message)
	}
}

// rateLimitText describes a usage limit with only what Claude Code reported.
func rateLimitText(l claude.RateLimitInfo) string {
	text := "Claude Code reports a usage limit warning"
	if l.Status == "rejected" {
		text = "Claude Code reports that a usage limit was reached"
	}
	if l.Utilization != nil {
		text += fmt.Sprintf(": %.0f%% used", *l.Utilization*100)
	}
	if l.ResetsAt != nil {
		text += ", resets " + time.Unix(*l.ResetsAt, 0).Local().Format("Jan 2 15:04")
	}
	return text + "."
}

// toolInput is the input of the tools Narby shows in detail.
type toolInput struct {
	Command      string `json:"command"`
	Description  string `json:"description"`
	FilePath     string `json:"file_path"`
	NotebookPath string `json:"notebook_path"`
	OldString    string `json:"old_string"`
	NewString    string `json:"new_string"`
	Content      string `json:"content"`
	NewSource    string `json:"new_source"`
	Edits        []struct {
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
	} `json:"edits"`
}

func parseInput(raw json.RawMessage) toolInput {
	var in toolInput
	_ = json.Unmarshal(raw, &in)
	return in
}

func isCommand(tool string) bool { return tool == "Bash" || tool == "PowerShell" }

func isFileChange(tool string) bool {
	return tool == "Edit" || tool == "MultiEdit" || tool == "Write" || tool == "NotebookEdit"
}

func (r *claudeRun) assistant(messageID string, b claude.Block) {
	switch b.Type {
	case "text":
		r.h.Event("message", map[string]string{"item_id": messageID, "text": b.Text})
	case "thinking":
		if b.Thinking != "" {
			r.h.Event("reasoning", map[string]string{"text": b.Thinking})
		}
	case "tool_use":
		r.mu.Lock()
		r.tools[b.ID] = b
		r.mu.Unlock()
		switch {
		case b.Name == exitPlanMode:
			// Claude Code's plan, offered for approval: Narby records it
			// as the turn's plan; see approve.
			var in struct {
				Plan string `json:"plan"`
			}
			if json.Unmarshal(b.Input, &in) == nil && in.Plan != "" {
				r.h.Event("plan", map[string]string{"item_id": b.ID, "text": in.Plan})
			}
		case isCommand(b.Name):
			r.h.Event("command.started", map[string]string{"item_id": b.ID, "command": parseInput(b.Input).Command, "cwd": r.cwd})
		case isFileChange(b.Name):
			// shown when it completes
		default:
			r.h.Event("item", map[string]string{"item_type": b.Name, "detail": head(compact(b.Input), 200)})
		}
	}
}

func (r *claudeRun) toolResult(b claude.Block) {
	r.mu.Lock()
	call, ok := r.tools[b.ToolUseID]
	declined := r.declined[b.ToolUseID]
	r.mu.Unlock()
	if !ok {
		return
	}
	status := "completed"
	switch {
	case declined:
		status = "declined"
	case b.IsError:
		status = "failed"
	}
	in := parseInput(call.Input)
	switch {
	case isCommand(call.Name):
		r.h.Event("command", map[string]any{
			"item_id": call.ID, "command": in.Command, "cwd": r.cwd, "status": status,
			"exit_code": nil, "duration_ms": nil, "output": tail(b.ResultText(), maxOutput),
		})
	case isFileChange(call.Name):
		kind := "update"
		if call.Name == "Write" {
			kind = "write"
		}
		r.h.Event("file_change", map[string]any{"item_id": call.ID, "status": status,
			"changes": []map[string]string{{"path": in.FilePath + in.NotebookPath, "kind": kind}}})
	}
}

// exitPlanMode is the tool with which Claude Code, in plan mode, offers its
// plan and asks to start working.
const exitPlanMode = "ExitPlanMode"

// approve asks the user about a permission prompt and waits for the answer.
// In plan mode nothing is asked: Claude Code may not leave plan mode, and
// requests to run commands are declined, so the turn changes nothing. A
// review's requests go to its Handler, which refuses each one.
func (r *claudeRun) approve(ctx context.Context, p claude.Permission) claude.Decision {
	r.mu.Lock()
	plan := r.opts.Plan
	r.mu.Unlock()
	if plan {
		r.mu.Lock()
		r.declined[p.ToolUseID] = true
		r.mu.Unlock()
		if p.ToolName == exitPlanMode {
			return claude.Decision{Message: "Narby recorded this plan for the user, who approves it in Narby before work starts. " +
				"Stop here without changing anything."}
		}
		return claude.Decision{Message: "This is a plan-mode turn: nothing may be run or changed. Finish the plan without it."}
	}
	r.mu.Lock()
	r.next++
	key := fmt.Sprint(r.next)
	answer := make(chan string, 1)
	r.waiting[key] = answer
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.waiting, key)
		r.mu.Unlock()
	}()
	if !r.h.Approval(key, r.approvalFor(p)) {
		return claude.Decision{Message: "The turn has ended."}
	}
	var decision string
	select {
	case decision = <-answer:
	case <-ctx.Done():
		r.h.Resolved(key)
		return claude.Decision{Message: "Nobody answered in time."}
	}
	if decision == "accept" {
		return claude.Decision{Allow: true}
	}
	r.mu.Lock()
	r.declined[p.ToolUseID] = true
	r.mu.Unlock()
	if decision == "cancel" {
		go r.h.Done("interrupted", "the user cancelled the turn")
		return claude.Decision{Message: "The user cancelled the turn."}
	}
	return claude.Decision{Message: "The user declined this. Continue without it, or ask how to proceed."}
}

func (r *claudeRun) approvalFor(p claude.Permission) ApprovalRequest {
	in := parseInput(p.Input)
	switch {
	case isCommand(p.ToolName):
		a := ApprovalRequest{Kind: "command", Detail: in.Command, Cwd: r.cwd, Reason: in.Description}
		if a.Detail == "" {
			a.Detail = "(command not given)"
		}
		return a
	case isFileChange(p.ToolName):
		path := in.FilePath + in.NotebookPath
		var diff []string
		change := func(old, new string) {
			for _, l := range lines(old) {
				diff = append(diff, "-"+l)
			}
			for _, l := range lines(new) {
				diff = append(diff, "+"+l)
			}
		}
		change(in.OldString, in.NewString+in.Content+in.NewSource)
		for _, e := range in.Edits {
			change(e.OldString, e.NewString)
		}
		if path == "" {
			path = "(file not given)"
		}
		return ApprovalRequest{Kind: "file_change", Detail: path, Diff: shown("--- "+path+"\n"+strings.Join(diff, "\n"), maxDiff)}
	default:
		return ApprovalRequest{Kind: "command", Detail: p.ToolName + " " + shown(compact(p.Input), 500), Cwd: r.cwd}
	}
}

// shown is s cut to n bytes, saying so: approving allows all of it.
func shown(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return fmt.Sprintf("%s… (cut: %d bytes in all, approving allows all of them)", s[:n], len(s))
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

func (r *claudeRun) Steer(context.Context, string) error {
	return errors.New("Claude Code cannot add to a running turn; queue the message instead")
}

func (r *claudeRun) Interrupt(context.Context) error {
	return errors.New("Claude Code has no supported way to interrupt a turn")
}

func (r *claudeRun) Answer(key, decision string) error {
	r.mu.Lock()
	answer := r.waiting[key]
	r.mu.Unlock()
	if answer == nil {
		return errors.New("claude is no longer waiting for this answer")
	}
	select {
	case answer <- decision:
	default:
	}
	return nil
}

func (r *claudeRun) Close() {
	r.mu.Lock()
	r.closed = true
	p := r.proc
	r.mu.Unlock()
	if p != nil {
		p.Close()
	}
}
