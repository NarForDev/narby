package claude

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"time"
)

// Permission is a permission prompt: the tool Claude wants to use, and how.
type Permission struct {
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
}

// Decision answers a Permission. Message tells Claude why it was denied.
type Decision struct {
	Allow   bool
	Message string
}

// Tool is another tool Narby's MCP server offers Claude Code, which may call
// it without a permission prompt.
type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	// Call runs the tool and returns what Claude gets back.
	Call func(ctx context.Context, args json.RawMessage) string
}

// approvalServer is the MCP server (streamable HTTP, JSON responses only)
// whose tool approve is Claude Code's --permission-prompt-tool; it also
// serves the Tools Narby adds. It listens on loopback and accepts only
// requests bearing its random token.
type approvalServer struct {
	ln      net.Listener
	srv     *http.Server
	token   string
	approve func(context.Context, Permission) Decision
	tools   []Tool
	ctx     context.Context // cancelled by close: waiting prompts are denied
	cancel  context.CancelFunc
}

func serveApprovals(approve func(context.Context, Permission) Decision, tools []Tool) (*approvalServer, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &approvalServer{ln: ln, token: hex.EncodeToString(key), approve: approve, tools: tools}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.srv = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go s.srv.Serve(ln)
	return s, nil
}

// config is the --mcp-config naming this server. The timeout keeps Claude
// Code waiting while the user decides.
func (s *approvalServer) config() []byte {
	data, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"narby": map[string]any{
		"type": "http", "url": "http://" + s.ln.Addr().String() + "/mcp",
		"headers": map[string]string{"Authorization": "Bearer " + s.token},
		"timeout": 86400000,
	}}})
	return data
}

func (s *approvalServer) close() {
	s.cancel()
	s.srv.Close()
}

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *approvalServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path != "/mcp":
		http.NotFound(w, r)
		return
	case subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.token)) != 1:
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	case r.Method != http.MethodPost: // no server-initiated stream
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.ID == nil { // a notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	result, rerr := s.handle(ctx, req)
	reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if rerr != nil {
		reply["error"] = rerr
	} else {
		reply["result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(reply)
}

var approveTool = map[string]any{
	"name":        "approve",
	"description": "Asks the Narby user whether Claude may use a tool.",
	"inputSchema": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tool_name":   map[string]string{"type": "string"},
			"input":       map[string]string{"type": "object"},
			"tool_use_id": map[string]string{"type": "string"},
		},
		"required": []string{"tool_name", "input"},
	},
}

func (s *approvalServer) handle(ctx context.Context, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		return map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": "narby", "version": "1"},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := []any{approveTool}
		for _, t := range s.tools {
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema})
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var named struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &named)
		for _, t := range s.tools {
			if named.Name == t.Name {
				return map[string]any{"content": []any{map[string]string{"type": "text", "text": t.Call(ctx, named.Arguments)}}}, nil
			}
		}
		var p struct {
			Name      string     `json:"name"`
			Arguments Permission `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Name != "approve" || p.Arguments.ToolName == "" {
			return nil, &rpcError{Code: -32602, Message: "expected a call to approve with tool_name and input"}
		}
		d := s.approve(ctx, p.Arguments)
		answer := map[string]any{"behavior": "deny", "message": d.Message}
		if d.Allow {
			input := p.Arguments.Input
			if input == nil {
				input = json.RawMessage("{}")
			}
			answer = map[string]any{"behavior": "allow", "updatedInput": input}
		}
		text, _ := json.Marshal(answer)
		return map[string]any{"content": []any{map[string]string{"type": "text", "text": string(text)}}}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found"}
	}
}
