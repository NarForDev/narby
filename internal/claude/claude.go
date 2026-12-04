// Package claude runs Claude Code headless for one turn: `claude -p` with
// stream-json input and output, signed in with the user's own Claude Code
// login, which Narby never reads. Permission prompts go to a local MCP tool
// served by this package (see approve.go), so the user answers them in Narby.
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/NarForDev/narby/internal/proc"
)

var ErrNotInstalled = errors.New("claude is not installed or not on PATH")

// DefaultCommand runs the claude on PATH.
var DefaultCommand = []string{"claude"}

// approvalTimeout bounds how long Claude Code waits for the user to answer a
// permission prompt (MCP_TOOL_TIMEOUT and the server's own timeout).
const approvalTimeout = "86400000" // 24h, in milliseconds

// maxLine bounds one line of Claude Code's output, which can hold a whole
// tool result; a variable so tests can lower it.
var maxLine = 16 << 20

// Options configure one run.
type Options struct {
	Command []string // DefaultCommand if empty
	Cwd     string
	// Resume continues the conversation with this session id.
	Resume string
	// Fork continues a copy of Resume in a new session (--fork-session),
	// leaving Resume unchanged.
	Fork bool
	// Model and Effort are passed as --model and --effort; "" leaves Claude
	// Code's own setting.
	Model, Effort string
	// PermissionMode is passed as --permission-mode; "" is "default".
	PermissionMode string
	// AppendSystemPrompt is added to Claude Code's system prompt. It is
	// passed in a file, never as an argument: on Windows arguments to a
	// .cmd shim pass through cmd.exe, which Go does not escape for.
	AppendSystemPrompt string
	// Message is called with each line Claude Code writes, in order, from one
	// goroutine.
	Message func(Message)
	// Approve answers a permission prompt; it may block until ctx ends.
	Approve func(ctx context.Context, p Permission) Decision
	// Tools are served beside approve, as mcp__narby__<name>, and allowed
	// without a permission prompt.
	Tools []Tool
}

// Process is a running `claude -p`. Closing it kills it and everything it
// started.
type Process struct {
	tree    *proc.Tree
	stdin   io.WriteCloser
	stderr  *tail
	srv     *approvalServer
	dir     string        // holds the MCP config
	exited  chan struct{} // closed when the process has exited
	waitErr error
	done    chan struct{} // closed after exiting and reading all output
	err     error
	once    sync.Once
}

// Start runs Claude Code in opts.Cwd. Send gives it the prompt.
func Start(opts Options) (*Process, error) {
	command := opts.Command
	if len(command) == 0 {
		command = DefaultCommand
	}
	srv, err := serveApprovals(opts.Approve, opts.Tools)
	if err != nil {
		return nil, err
	}
	p := &Process{srv: srv, stderr: &tail{limit: 8 << 10}, exited: make(chan struct{}), done: make(chan struct{})}
	if p.dir, err = os.MkdirTemp("", "narby-claude"); err != nil {
		srv.close()
		return nil, err
	}
	config := filepath.Join(p.dir, "mcp.json")
	if err := os.WriteFile(config, srv.config(), 0o600); err != nil {
		p.cleanup()
		return nil, err
	}
	mode := opts.PermissionMode
	if mode == "" {
		mode = "default"
	}
	args := append(command[1:len(command):len(command)],
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages",
		"--permission-mode", mode, "--permission-prompt-tool", "mcp__narby__approve",
		// Only Narby's MCP server and the user's own settings: hooks and MCP
		// servers in the worktree are content the agent itself can write.
		"--mcp-config", config, "--strict-mcp-config", "--setting-sources", "user")
	if mode == "plan" {
		// Plan mode alone still honours the user's permissions.allow rules,
		// so a read-only run also removes the tools that can change things.
		args = append(args, "--disallowedTools", "Bash,Edit,Write,MultiEdit,NotebookEdit,WebFetch,WebSearch")
	}
	if len(opts.Tools) > 0 {
		names := make([]string, len(opts.Tools))
		for i, t := range opts.Tools {
			names[i] = "mcp__narby__" + t.Name
		}
		args = append(args, "--allowedTools", strings.Join(names, ","))
	}
	if opts.Resume != "" {
		args = append(args, "--resume", opts.Resume)
		if opts.Fork {
			args = append(args, "--fork-session")
		}
	}
	if opts.Model != "" {
		args = append(args, "--model", opts.Model)
	}
	if opts.Effort != "" {
		args = append(args, "--effort", opts.Effort)
	}
	if opts.AppendSystemPrompt != "" {
		prompt := filepath.Join(p.dir, "system-prompt.md")
		if err := os.WriteFile(prompt, []byte(opts.AppendSystemPrompt), 0o600); err != nil {
			p.cleanup()
			return nil, err
		}
		args = append(args, "--append-system-prompt-file", prompt)
	}
	cmd := exec.Command(command[0], args...)
	cmd.Dir = opts.Cwd
	cmd.Env = append(os.Environ(), "MCP_TOOL_TIMEOUT="+approvalTimeout)
	noConsole(cmd)
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		p.cleanup()
		return nil, err
	}
	// An os.Pipe rather than StdoutPipe: Wait must not close the reader
	// before the last line has been read.
	stdout, w, err := os.Pipe()
	if err != nil {
		p.cleanup()
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = w, p.stderr
	p.tree, err = proc.Start(cmd)
	w.Close()
	if err != nil {
		stdout.Close()
		p.cleanup()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, ErrNotInstalled
		}
		return nil, fmt.Errorf("start claude: %w", err)
	}
	go func() { p.waitErr = p.tree.Wait(); close(p.exited) }()
	go p.read(stdout, opts.Message)
	return p, nil
}

func (p *Process) read(stdout *os.File, onMessage func(Message)) {
	defer stdout.Close()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, min(64<<10, maxLine)), maxLine)
	for scanner.Scan() {
		line := scanner.Bytes()
		var m Message
		if len(bytes.TrimSpace(line)) > 0 && json.Unmarshal(line, &m) == nil {
			onMessage(m)
		}
	}
	var tooLong error
	if errors.Is(scanner.Err(), bufio.ErrTooLong) {
		// Nothing reads the rest, so Claude Code would block writing it.
		tooLong = fmt.Errorf("claude wrote a line longer than %d bytes", maxLine)
		p.tree.Kill()
	}
	<-p.exited
	err := p.waitErr
	if msg := strings.TrimSpace(p.stderr.String()); msg != "" {
		err = fmt.Errorf("%v: %s", err, msg)
	}
	if tooLong != nil {
		err = tooLong
	}
	p.err = err
	close(p.done)
}

// Done is closed once Claude Code has exited and all its output was read.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err is how Claude Code exited, with what it wrote to stderr; valid after
// Done.
func (p *Process) Err() error { return p.err }

type userMessage struct {
	Type    string `json:"type"`
	Message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"message"`
	ParentToolUseID *string `json:"parent_tool_use_id"`
}

// Send gives Claude Code a user message.
func (p *Process) Send(text string) error {
	var m userMessage
	m.Type, m.Message.Role, m.Message.Content = "user", "user", text
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = p.stdin.Write(append(line, '\n'))
	return err
}

// Close kills Claude Code and its descendants, ends waiting permission
// prompts, and removes its temporary files. It waits for the process to
// exit but not for its output to be read, so Message may call it.
func (p *Process) Close() {
	p.once.Do(func() {
		p.stdin.Close()
		p.tree.Kill()
		<-p.exited
		p.cleanup()
	})
}

func (p *Process) cleanup() {
	p.srv.close()
	if p.dir != "" {
		os.RemoveAll(p.dir)
	}
}

// Message is one line of stream-json output. Which fields are set depends
// on Type: system (Subtype "init": SessionID, APIKeySource), assistant and
// user (Message), stream_event (Event), result (Subtype, IsError, Result,
// Usage, TotalCostUSD).
type Message struct {
	Type      string       `json:"type"`
	Subtype   string       `json:"subtype"`
	SessionID string       `json:"session_id"`
	Message   *Content     `json:"message"`
	Event     *StreamEvent `json:"event"`
	IsError   bool         `json:"is_error"`
	Result    string       `json:"result"`
	Errors    []string     `json:"errors"`
	Parent    *string      `json:"parent_tool_use_id"`
	// APIKeySource is where the session's API key came from: "none" (no
	// key: a claude.ai login, a bearer token or a cloud provider),
	// "ANTHROPIC_API_KEY", "apiKeyHelper" or "/login managed key".
	APIKeySource string `json:"apiKeySource"`
	// Usage is the turn's tokens in the main agent loop.
	Usage *Usage `json:"usage"`
	// TotalCostUSD is Claude Code's estimate of the conversation's cost so
	// far, including earlier runs it resumed.
	TotalCostUSD *float64 `json:"total_cost_usd"`
	// RateLimit is set on a rate_limit_event.
	RateLimit *RateLimitInfo `json:"rate_limit_info"`
}

// RateLimitInfo is a subscription usage limit Claude Code ran into.
// Status is "allowed", "allowed_warning" or "rejected"; ResetsAt is Unix
// seconds and Utilization a fraction, when reported.
type RateLimitInfo struct {
	Status      string   `json:"status"`
	ResetsAt    *int64   `json:"resetsAt"`
	Utilization *float64 `json:"utilization"`
}

// Usage is the Anthropic API's token count. InputTokens excludes the two
// cache counts.
type Usage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

// Content is an assistant or user message.
type Content struct {
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"` // a string, or []Block
}

// Blocks are the message's content blocks; none if its content is text.
func (c *Content) Blocks() []Block {
	var blocks []Block
	if c != nil {
		_ = json.Unmarshal(c.Content, &blocks)
	}
	return blocks
}

// Block is a content block: text (Text), thinking (Thinking), tool_use (ID,
// Name, Input) or tool_result (ToolUseID, Content, IsError).
type Block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"` // a string, or text blocks
	IsError   bool            `json:"is_error"`
}

// ResultText is a tool_result's text.
func (b Block) ResultText() string {
	var s string
	if json.Unmarshal(b.Content, &s) == nil {
		return s
	}
	var parts []Block
	_ = json.Unmarshal(b.Content, &parts)
	var texts []string
	for _, p := range parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// StreamEvent is a partial message: message_start (Message.ID) or
// content_block_delta (Delta: text_delta's Text, thinking_delta's Thinking).
type StreamEvent struct {
	Type    string `json:"type"`
	Message *struct {
		ID string `json:"id"`
	} `json:"message"`
	Delta *struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"delta"`
}

// tail keeps the last limit bytes written to it.
type tail struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.limit {
		t.buf = t.buf[len(t.buf)-t.limit:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
