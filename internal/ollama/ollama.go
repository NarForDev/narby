// Package ollama talks to the user's local Ollama server over its HTTP API
// (https://docs.ollama.com/api): it lists installed models and streams chats
// in which the model may call tools. It runs no tools itself.
package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// ErrUnreachable is a request that could not reach the server.
var ErrUnreachable = errors.New("cannot reach Ollama")

// DefaultHost is where Ollama listens unless OLLAMA_HOST says otherwise.
const DefaultHost = "http://127.0.0.1:11434"

const (
	maxErrorBody = 4 << 10
	maxLine      = 4 << 20  // one streamed chunk
	maxReply     = 1 << 20  // a whole reply's text
	maxTags      = 16 << 20 // the model list
)

// Host is the server's base URL: OLLAMA_HOST if set, like the ollama CLI
// reads it (scheme and port optional), otherwise DefaultHost.
func Host() string { return normalize(os.Getenv("OLLAMA_HOST")) }

func normalize(host string) string {
	host = strings.TrimRight(strings.TrimSpace(host), "/")
	if host == "" {
		return DefaultHost
	}
	if !strings.Contains(host, "://") {
		host = "http://" + host
	}
	u, err := url.Parse(host)
	if err != nil || u.Host == "" {
		return host // reported when it is used
	}
	name, port := u.Hostname(), u.Port()
	if name == "0.0.0.0" || name == "" { // a listen address, not one to connect to
		name = "127.0.0.1"
	}
	if port == "" {
		port = "11434"
	}
	u.Host = net.JoinHostPort(name, port)
	return u.String()
}

// Client calls one Ollama server.
type Client struct {
	base string
	http *http.Client
}

// New returns a client for the server at base, such as DefaultHost.
func New(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{}}
}

// Base is the server's URL.
func (c *Client) Base() string { return c.base }

// ModelInfo is one installed model, as GET /api/tags reports it.
type ModelInfo struct {
	Name string `json:"name"`
}

// Models lists the installed models.
func (c *Client) Models(ctx context.Context) ([]ModelInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Models []ModelInfo `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxTags)).Decode(&out); err != nil {
		return nil, fmt.Errorf("read Ollama's model list: %w", err)
	}
	return out.Models, nil
}

// Message is one chat message. A "tool" message carries a tool's result.
type Message struct {
	Role      string     `json:"role"`
	Content   string     `json:"content"`
	Thinking  string     `json:"thinking,omitempty"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	ToolName  string     `json:"tool_name,omitempty"`
}

// ToolCall is the model asking to run a tool.
type ToolCall struct {
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Index     int             `json:"index,omitempty"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"` // an object
}

// Tool is a function the model may call; Parameters is a JSON schema.
type Tool struct {
	Type     string   `json:"type"` // "function"
	Function Function `json:"function"`
}

type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ChatRequest is a POST /api/chat body; Chat always streams.
type ChatRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Tools    []Tool    `json:"tools,omitempty"`
	Stream   bool      `json:"stream"`
}

type chunk struct {
	Message Message `json:"message"`
	Done    bool    `json:"done"`
	Error   string  `json:"error"`
	// Set in the last chunk.
	PromptEvalCount int64 `json:"prompt_eval_count"`
	EvalCount       int64 `json:"eval_count"`
}

// Usage is the tokens one chat request used, as Ollama reports them when
// the reply is done: the prompt tokens it read and the tokens it wrote.
// Both are 0 if it did not report them.
type Usage struct {
	PromptTokens int64
	ReplyTokens  int64
}

// Chat streams the model's reply to req, calling onText with each piece of
// its text as it arrives, and returns the whole reply and the tokens it
// used. It ends early with ctx's error if ctx ends.
func (c *Client) Chat(ctx context.Context, req ChatRequest, onText func(string)) (Message, Usage, error) {
	req.Stream = true
	body, err := json.Marshal(req)
	if err != nil {
		return Message{}, Usage{}, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return Message{}, Usage{}, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := c.do(hreq)
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()
	reply := Message{Role: "assistant"}
	var content, thinking strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64<<10), maxLine)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ch chunk
		if err := json.Unmarshal(line, &ch); err != nil {
			return Message{}, Usage{}, fmt.Errorf("read Ollama's reply: %w", err)
		}
		if ch.Error != "" {
			return Message{}, Usage{}, fmt.Errorf("ollama: %s", ch.Error)
		}
		if ch.Message.Content != "" {
			content.WriteString(ch.Message.Content)
			if onText != nil {
				onText(ch.Message.Content)
			}
		}
		thinking.WriteString(ch.Message.Thinking)
		reply.ToolCalls = append(reply.ToolCalls, ch.Message.ToolCalls...)
		if content.Len()+thinking.Len() > maxReply {
			return Message{}, Usage{}, fmt.Errorf("ollama: the reply is longer than %d bytes", maxReply)
		}
		if ch.Done {
			reply.Content, reply.Thinking = content.String(), thinking.String()
			return reply, Usage{PromptTokens: ch.PromptEvalCount, ReplyTokens: ch.EvalCount}, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return Message{}, Usage{}, err
	}
	if err := scanner.Err(); err != nil {
		return Message{}, Usage{}, fmt.Errorf("read Ollama's reply: %w", err)
	}
	return Message{}, Usage{}, errors.New("ollama: the reply ended before it was done")
}

// do sends req, turning an unreachable server or an error status into an
// error that says what happened.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		if ctxErr := req.Context().Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w at %s (is it running? start it with `ollama serve`): %w", ErrUnreachable, c.base, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &e) != nil || e.Error == "" {
		e.Error = strings.TrimSpace(string(data))
	}
	return nil, fmt.Errorf("ollama: %s (HTTP %d)", e.Error, resp.StatusCode)
}
