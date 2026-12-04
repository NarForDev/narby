package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/NarForDev/narby/internal/ollama"
)

// Limits of an Ollama turn; variables so tests can lower them.
var (
	ollamaMaxRounds       = 25      // model replies with tool calls per turn
	ollamaHistoryMessages = 400     // messages kept for the next turn
	ollamaHistoryBytes    = 2 << 20 // their text, about
)

const ollamaSystemPrompt = `You are a coding agent working in a git worktree through tools.
Paths are relative to the worktree's root; you cannot reach outside it or into .git.
read_file returns a file's text and its sha256. To change an existing file, call
write_file with its whole new content and the sha256 from your latest read_file of
it; omit sha256 only to create a new file. run_command runs one program with its
arguments (no shell, so no pipes or globs) in the worktree once the user approves
it, and returns its exit code and output. Work in small steps and say briefly what
you changed.`

// ollamaReadOnlyPrompt replaces ollamaSystemPrompt in a review turn.
const ollamaReadOnlyPrompt = `You are reviewing code in a git worktree through tools, without changing anything.
Paths are relative to the worktree's root; you cannot reach outside it or into .git.
read_file returns a file's text; list_dir lists a directory's entries. You cannot
write files or run commands.`

// Ollama runs turns against the Ollama server at host (ollama.Host() if "")
// with Narby's own tool loop. Ollama keeps no conversations, so each thread's
// messages are kept in dir, one bounded JSON file per thread.
func Ollama(host, dir string) Provider {
	if host == "" {
		host = ollama.Host()
	}
	return ollamaProvider{client: ollama.New(host), dir: dir}
}

// ollamaAuth labels Ollama's usage: Narby signs in to nothing, it calls the
// Ollama server, local unless OLLAMA_HOST names another.
const ollamaAuth = "local"

type ollamaProvider struct {
	client *ollama.Client
	dir    string
}

func (ollamaProvider) Name() string { return "ollama" }

// Models lists the installed models. Ollama reports no efforts or
// personalities for them, and none is the default.
func (p ollamaProvider) Models(ctx context.Context) ([]Model, error) {
	infos, err := p.client.Models(ctx)
	if err != nil {
		return nil, ollamaError(err)
	}
	models := make([]Model, len(infos))
	for i, m := range infos {
		models[i] = Model{ID: m.Name, Name: m.Name}
	}
	return models, nil
}

// NormalizeSettings names a model without a tag by its ":latest" tag, as
// Ollama does and lists it. The tag follows the last "/", since a registry
// host may have a port ("host:5000/model").
func (ollamaProvider) NormalizeSettings(s Settings) Settings {
	if s.Model != "" && !strings.Contains(s.Model[strings.LastIndex(s.Model, "/")+1:], ":") {
		s.Model += ":latest"
	}
	return s
}

// Forget deletes the thread's history, which may hold file contents and
// command output.
func (p ollamaProvider) Forget(thread string) error {
	if !ollamaThread.MatchString(thread) {
		return nil
	}
	for _, name := range []string{thread + ".json", thread + ".json.tmp"} {
		if err := os.Remove(filepath.Join(p.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (p ollamaProvider) Open(_ context.Context, cwd string, h Handler) (Run, error) {
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &ollamaRun{client: p.client, dir: p.dir, cwd: cwd, root: root, h: h, usage: Usage{Auth: ollamaAuth},
		ctx: ctx, cancel: cancel, exited: make(chan struct{}), waiting: map[string]chan string{}}, nil
}

// ollamaRun runs one turn's loop on its own goroutine, which alone calls
// h.Done. It never calls the Handler while holding mu: Answer takes mu with
// the session locked.
type ollamaRun struct {
	client *ollama.Client
	dir    string
	cwd    string
	root   string // cwd with symbolic links resolved
	h      Handler
	ctx    context.Context // ends when the turn is interrupted or closed
	cancel context.CancelFunc

	exited chan struct{} // closed when the loop returns
	opts   TurnOptions   // set before Begin
	usage  Usage         // the turn's tokens so far; only the loop uses it

	mu          sync.Mutex
	running     bool // the loop is running the turn and has not yet ended it
	interrupted bool
	waiting     map[string]chan string // approval key -> the user's decision
	next        int
}

func (ollamaProvider) takesTurnOptions() {}

// setOptions is called before Begin starts the loop's goroutine.
func (r *ollamaRun) setOptions(o TurnOptions) { r.opts = o }

// ollamaInstructionFiles are the instruction files Narby gives Ollama
// models: AGENTS.md, which Codex and other agents also read, or the
// override that replaces it, at the worktree's root.
var ollamaInstructionFiles = codexInstructionFiles

// Instructions reports the instruction files Narby adds to an Ollama
// model's system prompt in cwd.
func (ollamaProvider) Instructions(cwd, base string) (Instructions, error) {
	files, _, err := findInstructions(cwd, base, ollamaInstructionFiles, "narby", false)
	return Instructions{Provider: "ollama", Files: files, Notes: []string{
		"Ollama loads no instruction files; Narby adds AGENTS.override.md, or else AGENTS.md, " +
			"from the worktree's root to the model's system prompt (32 KiB at most).",
	}}, err
}

// systemPrompt is the turn's system prompt: the tools it may use, the
// repository's instructions, the task brief and the personality profile.
func (r *ollamaRun) systemPrompt(repo string) string {
	base := ollamaSystemPrompt
	switch {
	case r.opts.review:
		base = ollamaReadOnlyPrompt
	case r.opts.Plan:
		base = ollamaPlanPrompt
	}
	var memory string
	if r.opts.Memory != nil {
		memory = memoryPrompt
	}
	return joinInstructions(base, memory, repo, r.opts.Brief, r.opts.Personality)
}

const ollamaPlanPrompt = `You are a coding agent working in a git worktree through tools.
Paths are relative to the worktree's root; you cannot reach outside it or into .git.
read_file returns a file's text; list_dir lists a directory.
` + planInstructions

func (r *ollamaRun) Begin(ctx context.Context, thread, prompt string, settings Settings) (string, error) {
	return r.begin(ctx, thread, "", prompt, settings)
}

// BeginFork continues a new thread holding a copy of thread from's history.
func (r *ollamaRun) BeginFork(ctx context.Context, from, prompt string, settings Settings) (string, error) {
	return r.begin(ctx, "", from, prompt, settings)
}

// NativeFork reports that Ollama conversations can be copied faithfully:
// Narby keeps their whole history itself.
func (ollamaProvider) NativeFork() bool { return true }

// begin continues thread, or a copy of thread from if it is not "".
func (r *ollamaRun) begin(ctx context.Context, thread, from, prompt string, settings Settings) (string, error) {
	if settings.Effort != "" {
		return "", errors.New("ollama: effort settings are not supported; clear them for this task")
	}
	if settings.Personality != "" && r.opts.Personality == "" {
		return "", errors.New("ollama does not offer personalities; add a personality profile with `narby personality add` or clear the personality setting")
	}
	if settings.Model == "" {
		return "", errors.New("ollama has no default model: choose one for this task with `narby task set <id> --model <name>` " +
			"(`narby models --provider ollama` or `ollama list` shows the installed ones)")
	}
	infos, err := r.client.Models(ctx)
	if err != nil {
		return "", ollamaError(err)
	}
	var names []string
	found := false
	for _, m := range infos {
		names = append(names, m.Name)
		found = found || m.Name == settings.Model || m.Name == settings.Model+":latest"
	}
	if !found {
		return "", fmt.Errorf("Ollama at %s has no model %q; install it with `ollama pull %s`, or choose an installed one: %s",
			r.client.Base(), settings.Model, settings.Model, strings.Join(names, ", "))
	}
	var repo string
	if !r.opts.review { // a review does not trust the worktree's instructions
		files, texts, err := findInstructions(r.cwd, r.opts.Base, ollamaInstructionFiles, "narby", true)
		if err != nil {
			return "", fmt.Errorf("read the repository's instructions: %w", err)
		}
		noticeInstructions(r.h, files)
		repo = instructionPrompt(files, texts)
	}
	system := r.systemPrompt(repo)
	var history []ollama.Message
	if from != "" {
		if history, err = r.read(from); err != nil {
			return "", fmt.Errorf("could not read the conversation to copy: %w", err)
		}
		thread = "ollama-" + randomHex(8) // saved, with the prompt, as the turn starts
		r.h.Thread(thread)
	} else {
		thread, history = r.load(thread)
	}
	r.mu.Lock()
	if r.ctx.Err() != nil {
		r.mu.Unlock()
		return "", errors.New("the turn was stopped")
	}
	r.running = true
	r.mu.Unlock()
	go func() {
		defer close(r.exited)
		state, message := r.converse(thread, settings.Model, system, history, prompt)
		if r.usage.InputTokens+r.usage.OutputTokens > 0 {
			r.h.Event("usage", r.usage)
		}
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
		r.h.Done(state, message) // which calls Close on this goroutine
	}()
	return "", nil
}

// ollamaError marks err as ErrUnavailable if the server could not be
// reached.
func ollamaError(err error) error {
	if errors.Is(err, ollama.ErrUnreachable) {
		return marked{err, ErrUnavailable}
	}
	return err
}

var ollamaThread = regexp.MustCompile(`^ollama-[0-9a-f]{16}$`)

// load returns the thread's earlier messages, or starts a new thread if
// there is none or they cannot be read.
func (r *ollamaRun) load(thread string) (string, []ollama.Message) {
	if ollamaThread.MatchString(thread) {
		history, err := r.read(thread)
		if err == nil {
			return thread, history
		}
		r.h.Event("notice", map[string]string{"text": fmt.Sprintf("Could not read the earlier conversation (%v); starting a new one.", err)})
	}
	thread = "ollama-" + randomHex(8)
	r.h.Thread(thread)
	return thread, nil
}

// read returns the thread's saved messages.
func (r *ollamaRun) read(thread string) ([]ollama.Message, error) {
	if !ollamaThread.MatchString(thread) {
		return nil, fmt.Errorf("%q is not an ollama conversation", thread)
	}
	data, err := os.ReadFile(r.historyPath(thread))
	var history []ollama.Message
	if err == nil {
		err = json.Unmarshal(data, &history)
	}
	return history, err
}

func (r *ollamaRun) historyPath(thread string) string { return filepath.Join(r.dir, thread+".json") }

// save keeps the thread's messages for the next turn, dropping the oldest
// turns beyond the limits.
func (r *ollamaRun) save(thread string, msgs []ollama.Message) {
	data, err := json.Marshal(boundHistory(msgs))
	if err == nil {
		err = os.MkdirAll(r.dir, 0o700)
	}
	if err == nil {
		tmp := r.historyPath(thread) + ".tmp"
		if err = os.WriteFile(tmp, data, 0o600); err == nil {
			err = os.Rename(tmp, r.historyPath(thread))
		}
	}
	if err != nil {
		r.h.Event("notice", map[string]string{"text": fmt.Sprintf("Could not save the conversation for the next turn: %v", err)})
	}
}

// boundHistory drops whole turns, oldest first, until msgs fit the limits
// or only the latest turn is left.
func boundHistory(msgs []ollama.Message) []ollama.Message {
	size := 0
	sizes := make([]int, len(msgs))
	for i, m := range msgs {
		sizes[i] = len(m.Content) + len(m.Thinking) + len(m.ToolName)
		for _, c := range m.ToolCalls {
			sizes[i] += len(c.Function.Name) + len(c.Function.Arguments)
		}
		size += sizes[i]
	}
	start := 0
	for start < len(msgs) && (len(msgs)-start > ollamaHistoryMessages || size > ollamaHistoryBytes) {
		next := -1
		for i := start + 1; i < len(msgs); i++ {
			if msgs[i].Role == "user" {
				next = i
				break
			}
		}
		if next < 0 {
			break
		}
		for _, s := range sizes[start:next] {
			size -= s
		}
		start = next
	}
	return msgs[start:]
}

// converse runs the turn: it sends the conversation to the model and runs
// the tools it calls until it answers without one. It returns how the turn
// ended.
func (r *ollamaRun) converse(thread, model, system string, msgs []ollama.Message, prompt string) (state, message string) {
	msgs = append(msgs, ollama.Message{Role: "user", Content: prompt})
	r.save(thread, msgs)
	tag := randomHex(4)
	tools := ollamaTools
	if r.opts.readOnly() {
		tools = ollamaReadTools
	}
	if r.opts.Memory != nil {
		tools = append(tools[:len(tools):len(tools)], memoryTools...)
	}
	for round := 0; round < ollamaMaxRounds; round++ {
		id := fmt.Sprintf("ollama-%s-%d", tag, round)
		req := ollama.ChatRequest{Model: model, Tools: tools,
			Messages: append([]ollama.Message{{Role: "system", Content: system}}, msgs...)}
		reply, used, err := r.client.Chat(r.ctx, req, func(text string) { r.h.Delta(id, text) })
		if err != nil {
			return r.stopped(err)
		}
		// Each round reads the whole conversation again, so it counts again.
		r.usage.InputTokens += used.PromptTokens
		r.usage.OutputTokens += used.ReplyTokens
		if reply.Thinking != "" {
			r.h.Event("reasoning", map[string]string{"text": reply.Thinking})
		}
		if reply.Content != "" {
			r.h.Event("message", map[string]string{"item_id": id, "text": reply.Content})
		}
		msgs = append(msgs, reply)
		if len(reply.ToolCalls) == 0 {
			r.save(thread, msgs)
			return "completed", ""
		}
		for i, call := range reply.ToolCalls {
			if err := r.ctx.Err(); err != nil { // stopped: run none of the rest
				r.save(thread, msgs)
				return r.stopped(err)
			}
			result, cancelled := r.call(fmt.Sprintf("%s-%d", id, i), call.Function)
			msgs = append(msgs, ollama.Message{Role: "tool", ToolName: call.Function.Name, Content: head(result, maxToolResult)})
			if cancelled {
				r.save(thread, msgs)
				if err := r.ctx.Err(); err != nil {
					return r.stopped(err)
				}
				return "interrupted", "the user cancelled the turn"
			}
		}
		r.save(thread, msgs)
		if err := r.ctx.Err(); err != nil {
			return r.stopped(err)
		}
	}
	return "failed", fmt.Sprintf("the model called tools for %d rounds without finishing, so the turn was stopped; "+
		"send another message to let it continue", ollamaMaxRounds)
}

// stopped is how the turn ends after err ended a request.
func (r *ollamaRun) stopped(err error) (string, string) {
	r.mu.Lock()
	interrupted := r.interrupted
	r.mu.Unlock()
	switch {
	case interrupted:
		return "interrupted", ""
	case r.ctx.Err() != nil:
		return "failed", "the turn was stopped"
	}
	return "failed", err.Error()
}

// ask asks the user to approve a and waits for the decision. A request the
// turn cannot show, or that the turn ends before answering, is cancelled.
func (r *ollamaRun) ask(a ApprovalRequest) string {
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
	if !r.h.Approval(key, a) {
		return "cancel"
	}
	select {
	case decision := <-answer:
		return decision
	case <-r.ctx.Done():
		r.h.Resolved(key)
		return "cancel"
	}
}

func (r *ollamaRun) Steer(context.Context, string) error {
	return errors.New("Ollama cannot add to a running turn; queue the message instead")
}

// Interrupt stops the request or command in flight; the turn then ends as
// interrupted.
func (r *ollamaRun) Interrupt(context.Context) error {
	r.mu.Lock()
	running := r.running
	r.interrupted = r.interrupted || running
	r.mu.Unlock()
	if !running {
		return errors.New("ollama is not running a turn")
	}
	r.cancel()
	return nil
}

func (r *ollamaRun) Answer(key, decision string) error {
	r.mu.Lock()
	answer := r.waiting[key]
	r.mu.Unlock()
	if answer == nil {
		return errors.New("ollama is no longer waiting for this answer")
	}
	select {
	case answer <- decision:
	default:
	}
	return nil
}

// Close stops the turn's request and any command it runs, and waits for the
// loop to return unless the loop itself is ending the turn.
func (r *ollamaRun) Close() {
	r.cancel()
	r.mu.Lock()
	wait := r.running
	r.mu.Unlock()
	if wait {
		<-r.exited
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
