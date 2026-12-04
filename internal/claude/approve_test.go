package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func post(t *testing.T, s *approvalServer, auth, body string) (*http.Response, map[string]json.RawMessage) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "http://"+s.ln.Addr().String()+"/mcp", bytes.NewBufferString(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var reply map[string]json.RawMessage
	json.NewDecoder(resp.Body).Decode(&reply)
	return resp, reply
}

func TestApprovalServerNeedsItsToken(t *testing.T) {
	called := false
	s, err := serveApprovals(func(context.Context, Permission) Decision { called = true; return Decision{Allow: true} }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{"command":"rm -rf /"}}}}`
	for _, auth := range []string{"", "Bearer wrong", s.token} {
		if resp, _ := post(t, s, auth, call); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("auth %q: %s", auth, resp.Status)
		}
	}
	if called {
		t.Fatal("an unauthenticated call reached approve")
	}
	var config struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(s.config(), &config); err != nil || !strings.HasPrefix(config.MCPServers["narby"].URL, "http://127.0.0.1:") {
		t.Fatalf("config %s", s.config())
	}
	_, reply := post(t, s, config.MCPServers["narby"].Headers["Authorization"], call)
	var result struct {
		Content []struct{ Text string } `json:"content"`
	}
	json.Unmarshal(reply["result"], &result)
	if !called || len(result.Content) != 1 || result.Content[0].Text != `{"behavior":"allow","updatedInput":{"command":"rm -rf /"}}` {
		t.Fatalf("reply %s", reply["result"])
	}
}

func TestClosingDeniesWaitingPrompts(t *testing.T) {
	waiting := make(chan struct{})
	ended := make(chan Decision, 1)
	s, err := serveApprovals(func(ctx context.Context, p Permission) Decision {
		close(waiting)
		<-ctx.Done()
		d := Decision{Message: "stopped"}
		ended <- d
		return d
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { // its reply is lost with the server; only the decision matters
		req, _ := http.NewRequest(http.MethodPost, "http://"+s.ln.Addr().String()+"/mcp",
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{}}}}`))
		req.Header.Set("Authorization", "Bearer "+s.token)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-waiting
	s.close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("a waiting prompt outlived the server")
	}
}

func TestApprovalServerServesNarbyTools(t *testing.T) {
	var got string
	tool := Tool{Name: "remember", Description: "Keep a note", InputSchema: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, args json.RawMessage) string { got = string(args); return "kept" }}
	s, err := serveApprovals(func(context.Context, Permission) Decision { return Decision{} }, []Tool{tool})
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	auth := "Bearer " + s.token
	_, reply := post(t, s, auth, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if !strings.Contains(string(reply["result"]), `"name":"approve"`) || !strings.Contains(string(reply["result"]), `"name":"remember"`) {
		t.Fatalf("tools/list: %s", reply["result"])
	}
	_, reply = post(t, s, auth, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"remember","arguments":{"text":"use decimal"}}}`)
	if got != `{"text":"use decimal"}` || !strings.Contains(string(reply["result"]), `"text":"kept"`) {
		t.Fatalf("call: args %s, reply %s", got, reply["result"])
	}
}
