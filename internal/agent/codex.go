package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"

	"github.com/NarForDev/narby/internal/codex"
)

// Codex runs each turn in its own Codex app-server, started with command
// (codex.DefaultCommand if nil). The conversation continues across turns
// through Codex's thread, which Codex keeps on disk.
func Codex(command []string, narbyVersion string) Provider {
	return codexProvider{command: command, narbyVersion: narbyVersion}
}

type codexProvider struct {
	command      []string
	narbyVersion string
}

func (codexProvider) Name() string { return "codex" }

// Models asks a Codex app-server for the models in Codex's picker. Codex
// offers no personalities: its personality setting is deprecated and no
// longer selects a style.
func (p codexProvider) Models(ctx context.Context) ([]Model, error) {
	srv, err := codex.Start(ctx, codex.Options{Command: p.command, NarbyVersion: p.narbyVersion})
	if err != nil {
		return nil, err
	}
	defer srv.Close()
	listed, err := srv.Models(ctx)
	if err != nil {
		return nil, marked{fmt.Errorf("list codex models: %w", err), ErrUnavailable}
	}
	models := make([]Model, len(listed))
	for i, m := range listed {
		models[i] = Model{ID: m.ID, Name: m.DisplayName, Default: m.IsDefault, DefaultEffort: m.DefaultReasoningEffort}
		if models[i].Name == "" {
			models[i].Name = m.ID
		}
		for _, e := range m.SupportedReasoningEfforts {
			models[i].Efforts = append(models[i].Efforts, e.ReasoningEffort)
		}
	}
	return models, nil
}

type codexRun struct {
	h   Handler
	srv *codex.Server
	cwd string

	mu     sync.Mutex
	opts   TurnOptions // set before Begin
	thread string
	turn   string
	files  map[string][]codex.FileChange // fileChange item id -> changes

	// usage is how the turn is counted; see addUsage.
	account   *codex.Account
	early     []codex.TokenUsageNotification // reports before the turn's id was known
	usageSeen bool
	usageBase codex.TokenUsage // the thread's total before the turn
	usageLast codex.TokenUsage // the thread's latest total
}

func (p codexProvider) Open(ctx context.Context, cwd string, h Handler) (Run, error) {
	r := &codexRun{h: h, cwd: cwd, files: map[string][]codex.FileChange{}}
	srv, err := codex.Start(ctx, codex.Options{
		Command: p.command, NarbyVersion: p.narbyVersion, Notify: r.notify, Request: r.request,
	})
	if err != nil {
		return nil, err
	}
	r.srv = srv
	// Who the turn is billed to, as Codex reports it; usage is recorded
	// without it if Codex cannot say.
	if st, err := srv.Account(ctx); err == nil {
		r.account = st.Account
	}
	go func() {
		<-srv.Done()
		h.Done("failed", fmt.Sprintf("codex stopped: %v", srv.Err()))
	}()
	return r, nil
}

func (codexProvider) takesTurnOptions() {}

func (r *codexRun) setOptions(o TurnOptions) {
	r.mu.Lock()
	r.opts = o
	r.mu.Unlock()
}

// codexInstructionFiles are the files Codex loads from a directory, the
// override first; the worktree's root is both the git root and the cwd, so
// it is the only directory Codex reads them from.
var codexInstructionFiles = [][]string{{"AGENTS.override.md", "AGENTS.md"}}

// Instructions reports the instruction files Codex loads itself in cwd,
// assuming Codex's default file names and size limit.
func (codexProvider) Instructions(cwd, base string) (Instructions, error) {
	files, _, err := findInstructions(cwd, base, codexInstructionFiles, "codex", false)
	return Instructions{Provider: "codex", Files: files, Notes: []string{
		"Codex reads these files itself; Narby adds nothing.",
		"Codex also loads AGENTS.md from its own home directory (~/.codex) if you have one.",
		"Codex's configuration can change the file names and the 32 KiB limit; Narby reports the defaults.",
	}}, err
}

func (r *codexRun) Begin(ctx context.Context, thread, prompt string, settings Settings) (string, error) {
	return r.begin(ctx, thread, "", prompt, settings)
}

// BeginFork copies the thread with Codex's thread/fork.
func (r *codexRun) BeginFork(ctx context.Context, from, prompt string, settings Settings) (string, error) {
	return r.begin(ctx, "", from, prompt, settings)
}

// NativeFork reports that Codex copies threads itself.
func (codexProvider) NativeFork() bool { return true }

// begin continues thread, or a copy of thread from if it is not "".
func (r *codexRun) begin(ctx context.Context, thread, from, prompt string, settings Settings) (string, error) {
	if err := CheckNames(settings); err != nil {
		return "", err
	}
	if settings.Personality != "" && r.opts.Personality == "" {
		return "", errors.New("codex does not offer personalities; add a personality profile with `narby personality add` or clear the personality setting")
	}
	policy := codex.Policy{Sandbox: "workspace-write", Approval: "on-request"}
	if r.opts.readOnly() {
		// Read-only, asking before almost everything; request declines
		// each ask (a plan's itself, a review's through its Handler). Not
		// "never", which could let configured MCP tools run without asking.
		policy = codex.Policy{Sandbox: "read-only", Approval: "untrusted"}
	} else if runtime.GOOS == "windows" {
		status, err := r.srv.SandboxReadiness(ctx)
		if err != nil || status != "ready" {
			if err != nil {
				status = err.Error()
			}
			policy = codex.Policy{Sandbox: "read-only", Approval: "untrusted"}
			r.h.Event("notice", map[string]string{"text": "Codex's Windows sandbox is not ready (" + status +
				"), so this turn is read-only and asks before almost every command. Run `codex` once to set the sandbox up."})
		}
	}
	policy.Developer = r.developerInstructions()
	if files, _, err := findInstructions(r.cwd, r.opts.Base, codexInstructionFiles, "codex", false); err == nil {
		noticeInstructions(r.h, files)
	}
	if from != "" {
		var err error
		if thread, err = r.srv.ForkThread(ctx, from, r.cwd, policy); err != nil {
			return "", fmt.Errorf("codex could not copy the conversation: %w", err)
		}
		r.h.Thread(thread)
	} else if thread != "" {
		if err := r.srv.ResumeThread(ctx, thread, r.cwd, policy); err != nil {
			r.h.Event("notice", map[string]string{"text": fmt.Sprintf("Could not resume the earlier conversation (%v); starting a new one.", err)})
			thread = ""
		}
	}
	if thread == "" {
		var err error
		if thread, err = r.srv.StartThread(ctx, r.cwd, policy); err != nil {
			return "", fmt.Errorf("start conversation: %w", err)
		}
		r.h.Thread(thread)
	}
	turn, err := r.srv.StartTurn(ctx, thread, r.cwd, prompt, policy, r.turnSettings(ctx, settings))
	if err != nil {
		return "", fmt.Errorf("start turn: %w", err)
	}
	r.mu.Lock()
	r.setTurnLocked(thread, turn)
	r.mu.Unlock()
	return turn, nil
}

// developerInstructions are what Narby adds to Codex's instructions for the
// turn: what plan mode is for, the task brief and the personality profile.
func (r *codexRun) developerInstructions() string {
	var plan string
	if r.opts.Plan {
		plan = planInstructions
	}
	return joinInstructions(plan, r.opts.Brief, r.opts.Personality)
}

// turnSettings is what the turn asks Codex for. Codex keeps a thread's
// model and effort for its later turns, so leaving one out would keep an
// earlier turn's choice after the user reset it to the default. An unset
// model is therefore sent as the one Codex lists as its default, and an
// unset effort as the chosen model's default effort. If Codex cannot list
// its models, unset settings are left out as before.
func (r *codexRun) turnSettings(ctx context.Context, s Settings) codex.TurnSettings {
	out := codex.TurnSettings{Model: s.Model, Effort: s.Effort}
	if out.Model != "" && out.Effort != "" {
		return out
	}
	listed, err := r.srv.Models(ctx)
	if err != nil {
		return out
	}
	if out.Model == "" {
		for _, m := range listed {
			if m.IsDefault {
				out.Model = m.ID
				break
			}
		}
	}
	if out.Effort == "" {
		for _, m := range listed {
			if m.ID == out.Model {
				out.Effort = m.DefaultReasoningEffort
				break
			}
		}
	}
	return out
}

func (r *codexRun) ids() (thread, turn string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.thread, r.turn
}

func (r *codexRun) Steer(ctx context.Context, text string) error {
	thread, turn := r.ids()
	if err := r.srv.Steer(ctx, thread, turn, text); err != nil {
		return fmt.Errorf("Codex did not take the message: %w", err)
	}
	return nil
}

func (r *codexRun) Interrupt(ctx context.Context) error {
	thread, turn := r.ids()
	return r.srv.Interrupt(ctx, thread, turn)
}

func (r *codexRun) Answer(key, decision string) error {
	if err := r.srv.Reply(json.RawMessage(key), codex.ApprovalDecision{Decision: decision}); err != nil {
		return fmt.Errorf("answer codex: %w", err)
	}
	return nil
}

func (r *codexRun) Close() { r.srv.Close() }

func (r *codexRun) notify(n codex.Notification) {
	switch n.Method {
	case "item/agentMessage/delta":
		var d codex.Delta
		if json.Unmarshal(n.Params, &d) == nil {
			r.h.Delta(d.ItemID, d.Delta)
		}
	case "item/reasoning/summaryTextDelta":
		var d codex.Delta
		if json.Unmarshal(n.Params, &d) == nil {
			r.h.StepDelta("reasoning.delta", d.ItemID, d.Delta)
		}
	case "item/reasoning/summaryPartAdded":
		// Later parts start a line, as the stored reasoning joins them.
		var p codex.SummaryPart
		if json.Unmarshal(n.Params, &p) == nil && p.SummaryIndex > 0 {
			r.h.StepDelta("reasoning.delta", p.ItemID, "\n")
		}
	case "item/commandExecution/outputDelta":
		var d codex.Delta
		if json.Unmarshal(n.Params, &d) == nil {
			r.h.StepDelta("output.delta", d.ItemID, d.Delta)
		}
	case "item/started":
		var it codex.ItemNotification
		if json.Unmarshal(n.Params, &it) != nil {
			return
		}
		switch it.Item.Type {
		case "commandExecution":
			r.h.Event("command.started", map[string]string{"item_id": it.Item.ID, "command": it.Item.Command, "cwd": it.Item.Cwd})
		case "fileChange":
			r.mu.Lock()
			r.files[it.Item.ID] = it.Item.Changes
			r.mu.Unlock()
		}
	case "item/completed":
		var it codex.ItemNotification
		if json.Unmarshal(n.Params, &it) == nil {
			r.completed(it.Item)
		}
	case "turn/completed":
		var tn codex.TurnNotification
		if json.Unmarshal(n.Params, &tn) != nil {
			return
		}
		state := tn.Turn.Status
		if state != "completed" && state != "interrupted" {
			state = "failed"
		}
		var message string
		if tn.Turn.Error != nil {
			message = tn.Turn.Error.Message
		}
		if u, ok := r.usage(); ok {
			r.h.Event("usage", u)
		}
		r.h.Done(state, message)
	case "thread/tokenUsage/updated":
		var tu codex.TokenUsageNotification
		if json.Unmarshal(n.Params, &tu) == nil {
			r.addUsage(tu)
		}
	case "error":
		var e codex.ErrorNotification
		if json.Unmarshal(n.Params, &e) == nil && !e.WillRetry {
			r.h.Event("error", map[string]string{"message": e.Error.Message})
		}
	case "serverRequest/resolved":
		var rr codex.RequestResolved
		if json.Unmarshal(n.Params, &rr) == nil {
			r.h.Resolved(string(rr.RequestID))
		}
	}
}

// addUsage follows the thread's token total through the turn. The total
// before the turn's first model request is that request's total minus its
// own usage, which holds whether or not Codex carried the thread's earlier
// total over when it resumed the thread.
//
// Only this turn's reports count. One that arrives before Codex has said
// which turn this is waits in early until it has.
func (r *codexRun) addUsage(n codex.TokenUsageNotification) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.turn == "" {
		r.early = append(r.early, n)
		return
	}
	r.addUsageLocked(n)
}

// setTurnLocked records the turn's id and counts the reports that arrived
// before it, if they are this turn's.
func (r *codexRun) setTurnLocked(thread, turn string) {
	r.thread, r.turn = thread, turn
	early := r.early
	r.early = nil
	for _, n := range early {
		r.addUsageLocked(n)
	}
}

func (r *codexRun) addUsageLocked(n codex.TokenUsageNotification) {
	if n.TurnID != r.turn {
		return
	}
	if !r.usageSeen {
		r.usageSeen = true
		r.usageBase = n.TokenUsage.Total.Sub(n.TokenUsage.Last)
	}
	r.usageLast = n.TokenUsage.Total
}

// usage is the turn's usage event, if Codex reported any tokens.
func (r *codexRun) usage() (Usage, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.usageSeen {
		return Usage{}, false
	}
	d := r.usageLast.Sub(r.usageBase)
	u := Usage{InputTokens: d.InputTokens, CachedInputTokens: d.CachedInputTokens, OutputTokens: d.OutputTokens}
	if r.account != nil {
		u.Auth, u.Plan = r.account.Type, r.account.PlanType
	}
	return u, true
}

func (r *codexRun) completed(item codex.Item) {
	switch item.Type {
	case "agentMessage":
		r.h.Event("message", map[string]string{"item_id": item.ID, "text": item.Text})
	case "reasoning":
		if len(item.Summary) > 0 {
			r.h.Event("reasoning", map[string]string{"text": strings.Join(item.Summary, "\n")})
		}
	case "commandExecution":
		var output string
		if item.AggregatedOutput != nil {
			output = tail(*item.AggregatedOutput, maxOutput)
		}
		r.h.Event("command", map[string]any{
			"item_id": item.ID, "command": item.Command, "cwd": item.Cwd, "status": item.Status,
			"exit_code": item.ExitCode, "duration_ms": item.DurationMs, "output": output,
		})
	case "fileChange":
		changes := make([]map[string]string, len(item.Changes))
		for i, c := range item.Changes {
			changes[i] = map[string]string{"path": c.Path, "kind": c.Kind.Type}
		}
		r.h.Event("file_change", map[string]any{"item_id": item.ID, "status": item.Status, "changes": changes})
	case "userMessage":
		// already recorded as the turn's prompt
	default:
		detail := item.Query
		if item.Tool != "" {
			detail = item.Server + "/" + item.Tool
		}
		r.h.Event("item", map[string]string{"item_type": item.Type, "detail": detail})
	}
}

// request turns Codex's approval requests into ApprovalRequests. It reports
// false for requests Narby does not handle, which are then refused.
func (r *codexRun) request(req codex.Request) bool {
	r.mu.Lock()
	plan := r.opts.Plan
	r.mu.Unlock()
	if plan {
		// A plan turn is read-only: whatever Codex asks to do is declined.
		r.h.Event("notice", map[string]string{"text": "Plan mode: Narby declined Codex's request to run a command or change files; " +
			"this turn cannot change anything."})
		return false
	}
	var a ApprovalRequest
	switch req.Method {
	case "item/commandExecution/requestApproval":
		var p codex.CommandApproval
		if json.Unmarshal(req.Params, &p) != nil {
			return false
		}
		a = ApprovalRequest{Kind: "command", Detail: p.Command, Cwd: p.Cwd, Reason: p.Reason}
		if a.Detail == "" {
			a.Detail = "(command not given)"
		}
	case "item/fileChange/requestApproval":
		var p codex.FileChangeApproval
		if json.Unmarshal(req.Params, &p) != nil {
			return false
		}
		var paths, diffs []string
		r.mu.Lock()
		for _, c := range r.files[p.ItemID] {
			paths = append(paths, c.Path)
			diffs = append(diffs, "--- "+c.Path+"\n"+c.Diff)
		}
		r.mu.Unlock()
		a = ApprovalRequest{Kind: "file_change", Detail: strings.Join(paths, ", "), Reason: p.Reason, Diff: head(strings.Join(diffs, "\n"), maxDiff)}
		if a.Detail == "" {
			a.Detail = "(files not given)"
		}
		if p.GrantRoot != "" {
			a.Detail += " and write access to " + p.GrantRoot
		}
	default:
		return false
	}
	return r.h.Approval(string(req.ID), a)
}
