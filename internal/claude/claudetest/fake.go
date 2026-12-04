// Package claudetest is a scripted stand-in for `claude -p`, so tests never
// start the real Claude Code or make inference requests. The fake is the test
// binary itself, re-executed: a package's TestMain must call Main first.
//
// A turn follows a script chosen by words in its prompt:
//
//	(default)  streams a message and completes, reporting usage
//	"run"      asks the permission tool about `go test ./...`, then runs it or not
//	"edit"     asks the permission tool about an edit to main.go
//	"fail"     reports an error result
//	"crash"    exits without a result
//	"wait"     streams a message, then waits until killed
//	"limit"    reports a usage limit warning, then completes
//	"propose"  offers a plan with ExitPlanMode, asking the permission tool
//	"flood"    writes one 1 MiB line, then waits until killed
//
// Like Claude Code, it then waits for more input until stdin closes. The
// log shows the content of --append-system-prompt-file as "file:<content>".
package claudetest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

const marker = "narby-fake-claude"

// Options configure the fake.
type Options struct {
	// ResumeFails makes --resume fail, as for a deleted conversation.
	ResumeFails bool
	// ResumeCrashes makes --resume exit at once for another reason.
	ResumeCrashes bool
	// SessionID, if set, is the session id reported instead of a UUID.
	SessionID string
	// LogFile, if set, receives each run's arguments, one JSON array per line.
	LogFile string
}

// Command returns the command that runs the fake with opts.
func Command(t testing.TB, opts Options) []string {
	encoded, err := json.Marshal(opts)
	if err != nil {
		t.Fatal(err)
	}
	return []string{os.Args[0], marker, string(encoded)}
}

// ReadLog returns the arguments of each run logged to path, oldest first.
func ReadLog(t testing.TB, path string) [][]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var runs [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var args []string
		if line != "" && json.Unmarshal([]byte(line), &args) == nil {
			runs = append(runs, args)
		}
	}
	return runs
}

// Main runs the fake and exits if this process was started by Command;
// otherwise it returns at once.
func Main() {
	if len(os.Args) < 3 || os.Args[1] != marker {
		return
	}
	var opts Options
	if err := json.Unmarshal([]byte(os.Args[2]), &opts); err != nil {
		fmt.Fprintln(os.Stderr, "bad fake options:", err)
		os.Exit(2)
	}
	args := os.Args[3:]
	if opts.LogFile != "" {
		logged := append([]string(nil), args...)
		for i, a := range logged {
			if a == "--append-system-prompt-file" && i+1 < len(logged) {
				data, err := os.ReadFile(logged[i+1])
				if err != nil {
					fail("read --append-system-prompt-file: %v", err)
				}
				logged[i+1] = "file:" + string(data)
			}
		}
		line, _ := json.Marshal(logged)
		f, err := os.OpenFile(opts.LogFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			f.Write(append(line, '\n'))
			f.Close()
		}
	}
	resume := flag(args, "--resume")
	if resume != "" && opts.ResumeFails {
		fmt.Fprintln(os.Stderr, "No conversation found with session ID:", resume)
		os.Exit(1)
	}
	if resume != "" && opts.ResumeCrashes {
		fmt.Fprintln(os.Stderr, "error: unknown option")
		os.Exit(1)
	}
	in := bufio.NewReader(os.Stdin)
	line, err := in.ReadBytes('\n')
	var m struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err != nil || json.Unmarshal(line, &m) != nil {
		fmt.Fprintln(os.Stderr, "expected a stream-json user message")
		os.Exit(2)
	}
	// Session ids are UUIDs, as Claude Code's are; a fork's differs from
	// the one it copies.
	session := resume
	if session == "" {
		session = fmt.Sprintf("%08x-0000-4000-8000-%012x", os.Getpid(), 1)
	} else if slices.Contains(args, "--fork-session") {
		session = fmt.Sprintf("%08x-0000-4000-8000-%012x", os.Getpid(), 2)
	}
	if opts.SessionID != "" {
		session = opts.SessionID
	}
	f := fake{session: session, config: flag(args, "--mcp-config")}
	keySource := "none" // as Claude Code reports it; -p always uses the key when set
	if os.Getenv("ANTHROPIC_API_KEY") != "" {
		keySource = "ANTHROPIC_API_KEY"
	}
	f.emit(map[string]any{"type": "system", "subtype": "init", "session_id": session, "apiKeySource": keySource})
	f.script(m.Message.Content)
	io.Copy(io.Discard, in) // wait for more input, as Claude Code does
	os.Exit(0)
}

func flag(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

type fake struct {
	session string
	config  string
}

func (f fake) emit(v map[string]any) {
	v["session_id"] = f.session
	if _, ok := v["parent_tool_use_id"]; !ok {
		v["parent_tool_use_id"] = nil
	}
	line, _ := json.Marshal(v)
	os.Stdout.Write(append(line, '\n'))
}

func (f fake) say(id, text string) {
	f.emit(map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start", "message": map[string]string{"id": id}}})
	for _, part := range []string{text[:len(text)/2], text[len(text)/2:]} {
		f.emit(map[string]any{"type": "stream_event", "event": map[string]any{
			"type": "content_block_delta", "delta": map[string]string{"type": "text_delta", "text": part}}})
	}
	f.emit(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "content": []any{
		map[string]string{"type": "text", "text": text}}}})
}

func (f fake) done() {
	f.emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "done"})
}

func (f fake) script(prompt string) {
	switch {
	case strings.Contains(prompt, "narrate"):
		// Thinking streams before its block completes.
		f.emit(map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start", "message": map[string]string{"id": "m0"}}})
		f.emit(map[string]any{"type": "stream_event", "event": map[string]any{
			"type": "content_block_delta", "delta": map[string]string{"type": "thinking_delta", "thinking": "Greet"}}})
		f.emit(map[string]any{"type": "assistant", "message": map[string]any{"id": "m0", "content": []any{
			map[string]string{"type": "thinking", "thinking": "Greet"}}}})
		f.say("m1", "Hello.")
		f.done()
	case strings.Contains(prompt, "flood"):
		f.say("m1", strings.Repeat("x", 1<<20))
	case strings.Contains(prompt, "crash"):
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(3)
	case strings.Contains(prompt, "fail"):
		f.emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "errors": []string{"model overloaded"}})
	case strings.Contains(prompt, "wait"):
		f.say("m1", "Working.")
	case strings.Contains(prompt, "limit"):
		f.emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "allowed", "utilization": 0.2}})
		f.emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "allowed_warning", "utilization": 0.9, "resetsAt": 1893456000}})
		f.say("m1", "Nearly out.")
		f.done()
	case strings.Contains(prompt, "propose"):
		f.tool("ExitPlanMode", map[string]string{"plan": "1. Fix the timeout.\n2. Add a test."}, "approved", "Starting.")
	case strings.Contains(prompt, "run"):
		f.tool("Bash", map[string]string{"command": "go test ./...", "description": "run the tests"}, "ok", "Tests pass.")
	case strings.Contains(prompt, "edit"):
		f.tool("Edit", map[string]string{"file_path": "main.go", "old_string": "a", "new_string": "b"}, "edited", "Edited.")
	default:
		f.emit(map[string]any{"type": "assistant", "message": map[string]any{"id": "m0", "content": []any{
			map[string]string{"type": "thinking", "thinking": "Greeting."}}}})
		f.say("m1", "Hello.")
		// Usage as Claude Code reports it: the turn's tokens, and its
		// estimate of the whole conversation's cost.
		f.emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "done",
			"total_cost_usd": 0.0125, "usage": map[string]int{
				"input_tokens": 10, "output_tokens": 50, "cache_creation_input_tokens": 200, "cache_read_input_tokens": 1000}})
	}
}

// tool asks the permission tool about a call, then reports its result.
func (f fake) tool(name string, input map[string]string, output, after string) {
	f.emit(map[string]any{"type": "assistant", "message": map[string]any{"id": "m1", "content": []any{
		map[string]any{"type": "tool_use", "id": "tu1", "name": name, "input": input}}}})
	behavior, message := f.ask(name, input)
	result := map[string]any{"type": "tool_result", "tool_use_id": "tu1", "content": output}
	if behavior != "allow" {
		result = map[string]any{"type": "tool_result", "tool_use_id": "tu1", "is_error": true, "content": message}
		after = "Skipped."
	}
	f.emit(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{result}}})
	f.say("m2", after)
	f.done()
}

// ask calls the permission prompt tool as Claude Code does: over MCP, with
// the server and header from --mcp-config.
func (f fake) ask(name string, input map[string]string) (behavior, message string) {
	var config struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	data, err := os.ReadFile(f.config)
	if err != nil || json.Unmarshal(data, &config) != nil {
		fail("read --mcp-config: %v", err)
	}
	server := config.MCPServers["narby"]
	call := func(id int, method string, params any) json.RawMessage {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		req, _ := http.NewRequest(http.MethodPost, server.URL, bytes.NewReader(body))
		for k, v := range server.Headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			fail("%s: %v", method, err)
		}
		defer resp.Body.Close()
		var reply struct {
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if json.NewDecoder(resp.Body).Decode(&reply) != nil || reply.Error != nil {
			fail("%s: %s %s", method, resp.Status, reply.Error)
		}
		return reply.Result
	}
	call(1, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}})
	result := call(2, "tools/call", map[string]any{"name": "approve", "arguments": map[string]any{
		"tool_name": name, "input": input, "tool_use_id": "tu1"}})
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	var answer struct {
		Behavior string `json:"behavior"`
		Message  string `json:"message"`
	}
	if json.Unmarshal(result, &r) != nil || len(r.Content) != 1 || json.Unmarshal([]byte(r.Content[0].Text), &answer) != nil {
		fail("unexpected approve result %s", result)
	}
	return answer.Behavior, answer.Message
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(4)
}
