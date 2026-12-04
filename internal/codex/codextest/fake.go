// Package codextest is a scripted stand-in for `codex app-server`, so tests
// never start the real Codex or make inference requests. The fake is the test
// binary itself, re-executed: a package's TestMain must call Main first.
//
// A turn follows a script chosen by words in its prompt:
//
//	(default)  streams a message, reports a web search and token usage, completes
//	"run"      asks to approve `go test ./...`, then runs it or not
//	"edit"     asks to approve a change to main.go
//	"resolve"  asks to approve a command, then withdraws the request
//	"fail"     reports a model error and fails the turn
//	"crash"    exits in the middle of the turn
//	"wait"     streams a message, then waits until interrupted
//	"stall"    like "wait", but ignores turn/interrupt
//
// model/list reports gpt-fake (the default; efforts low, medium, high) and,
// on a second page, gpt-fake-mini (low, medium). Turns accept any settings;
// LogFile records what each request asked for.
package codextest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const marker = "narby-fake-codex"

// Options configure one fake app-server.
type Options struct {
	Version    string // reported codex version; "0.159.2" if empty
	LoginError string // if set, sign-in completes with this error
	// LoginPending leaves a started sign-in waiting, as if the user never
	// finished it in the browser.
	LoginPending bool
	// StateFile holds the sign-in state, so it survives across processes as
	// Codex's own credentials do.
	StateFile string
	// Sandbox is the Windows sandbox readiness reported; "ready" if empty.
	Sandbox string
	// ResumeFails makes thread/resume and thread/fork fail, as for a deleted
	// conversation.
	ResumeFails bool
	// ModelCursor, if set, is the nextCursor of every model/list page, so a
	// client that follows it never reaches the end.
	ModelCursor string
	// LogFile, if set, receives every request the fake gets, one JSON object
	// per line; see ReadLog.
	LogFile string
}

// Command returns the command that runs a fake app-server with opts. Unset
// StateFile defaults to a file in a temporary directory, signed out.
func Command(t testing.TB, opts Options) []string {
	if opts.Version == "" {
		opts.Version = "0.159.2"
	}
	if opts.StateFile == "" {
		opts.StateFile = filepath.Join(t.TempDir(), "codex-state")
	}
	encoded, err := json.Marshal(opts)
	if err != nil {
		t.Fatal(err)
	}
	return []string{os.Args[0], marker, string(encoded)}
}

// Logged is one request the fake received.
type Logged struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// ReadLog returns the requests logged to path, oldest first.
func ReadLog(t testing.TB, path string) []Logged {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var logged []Logged
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var l Logged
		if line != "" && json.Unmarshal([]byte(line), &l) == nil {
			logged = append(logged, l)
		}
	}
	return logged
}

// Main serves as a fake app-server and exits if this process was started by
// Command; otherwise it returns at once.
func Main() {
	if len(os.Args) != 3 || os.Args[1] != marker {
		return
	}
	var opts Options
	if err := json.Unmarshal([]byte(os.Args[2]), &opts); err != nil {
		fmt.Fprintln(os.Stderr, "bad fake options:", err)
		os.Exit(2)
	}
	f := &fake{opts: opts, out: json.NewEncoder(os.Stdout), waiting: map[string]chan json.RawMessage{}}
	f.serve()
	os.Exit(0)
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type fake struct {
	opts Options

	mu      sync.Mutex
	out     *json.Encoder
	next    int
	waiting map[string]chan json.RawMessage // our requests awaiting Narby's reply
	thread  string
	// interrupt is closed by turn/interrupt; a new one is made per turn.
	interrupt chan struct{}
	running   string // the running turn's id, or empty
}

func (f *fake) send(v map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.out.Encode(v)
}

func (f *fake) reply(id json.RawMessage, result any) {
	f.send(map[string]any{"id": id, "result": result})
}

func (f *fake) notify(method string, params any) {
	f.send(map[string]any{"method": method, "params": params, "emittedAtMs": 1})
}

// ask sends a request to Narby and waits for the reply's result; an error
// reply returns nil.
func (f *fake) ask(method string, params map[string]any) (string, json.RawMessage) {
	f.mu.Lock()
	f.next++
	id := fmt.Sprintf("srv-%d", f.next)
	reply := make(chan json.RawMessage, 1)
	f.waiting[`"`+id+`"`] = reply
	f.mu.Unlock()
	f.send(map[string]any{"id": id, "method": method, "params": params})
	return id, <-reply
}

func (f *fake) log(m message) {
	if f.opts.LogFile == "" {
		return
	}
	line, _ := json.Marshal(Logged{Method: m.Method, Params: m.Params})
	file, err := os.OpenFile(f.opts.LogFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		file.Write(append(line, '\n'))
		file.Close()
	}
}

func (f *fake) serve() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 16<<20)
	for in.Scan() {
		var m message
		if json.Unmarshal(in.Bytes(), &m) != nil || m.ID == nil {
			continue // notifications such as initialized
		}
		if m.Method == "" { // Narby's reply to one of our requests
			f.mu.Lock()
			reply, ok := f.waiting[string(m.ID)]
			delete(f.waiting, string(m.ID))
			f.mu.Unlock()
			if ok {
				if m.Error != nil {
					reply <- nil
				} else {
					reply <- m.Result
				}
			}
			continue
		}
		f.log(m)
		// Like the real server, interleave unrelated notifications.
		f.notify("remoteControl/status/changed", map[string]any{"status": "disabled"})
		f.handle(m)
	}
}

func (f *fake) handle(m message) {
	switch m.Method {
	case "initialize":
		f.reply(m.ID, map[string]any{
			"userAgent": "narby/" + f.opts.Version + " (fake)", "codexHome": filepath.Dir(f.opts.StateFile),
			"platformFamily": "test", "platformOs": "test",
		})
	case "account/read":
		var account any
		data, _ := os.ReadFile(f.opts.StateFile)
		switch {
		case string(data) == "signed-in":
			account = map[string]any{"type": "chatgpt", "email": "dev@example.test", "planType": "plus"}
		case strings.HasPrefix(string(data), "apikey:"):
			account = map[string]any{"type": "apiKey"}
		}
		f.reply(m.ID, map[string]any{"account": account, "requiresOpenaiAuth": true})
	case "account/login/start":
		f.login(m)
	case "account/rateLimits/read":
		if data, _ := os.ReadFile(f.opts.StateFile); string(data) != "signed-in" {
			f.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "chatgpt authentication required to read rate limits"}})
			return
		}
		window := func(used, mins int, resets int64) map[string]any {
			return map[string]any{"usedPercent": used, "windowDurationMins": mins, "resetsAt": resets}
		}
		codexLimit := map[string]any{"limitId": "codex", "limitName": nil, "planType": "plus",
			"primary": window(42, 300, 1893456000), "secondary": window(7, 10080, 1893888000)}
		f.reply(m.ID, map[string]any{"rateLimits": codexLimit, "rateLimitsByLimitId": map[string]any{"codex": codexLimit}})
	case "account/logout":
		_ = os.Remove(f.opts.StateFile)
		f.reply(m.ID, map[string]any{})
	case "windowsSandbox/readiness":
		status := f.opts.Sandbox
		if status == "" {
			status = "ready"
		}
		f.reply(m.ID, map[string]any{"status": status})
	case "model/list":
		f.listModels(m)
	case "thread/start":
		f.thread = fmt.Sprintf("thread-%d", os.Getpid())
		f.reply(m.ID, map[string]any{"thread": map[string]any{"id": f.thread}})
	case "thread/resume":
		var p struct {
			ThreadID string `json:"threadId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if f.opts.ResumeFails {
			f.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "no rollout found for thread id " + p.ThreadID}})
			return
		}
		f.thread = p.ThreadID
		f.reply(m.ID, map[string]any{"thread": map[string]any{"id": f.thread}})
	case "thread/fork":
		var p struct {
			ThreadID string `json:"threadId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if f.opts.ResumeFails {
			f.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "no rollout found for thread id " + p.ThreadID}})
			return
		}
		f.thread = fmt.Sprintf("fork-of-%s-%d", p.ThreadID, os.Getpid())
		f.reply(m.ID, map[string]any{"thread": map[string]any{"id": f.thread}})
	case "turn/start":
		var p struct {
			Input []struct {
				Text string `json:"text"`
			} `json:"input"`
			Cwd string `json:"cwd"`
		}
		_ = json.Unmarshal(m.Params, &p)
		prompt := ""
		if len(p.Input) > 0 {
			prompt = p.Input[0].Text
		}
		turn := fmt.Sprintf("turn-%d", time.Now().UnixNano())
		interrupt := make(chan struct{})
		f.mu.Lock()
		f.interrupt = interrupt
		f.running = turn
		f.mu.Unlock()
		f.reply(m.ID, map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress", "items": []any{}}})
		go f.runTurn(turn, prompt, p.Cwd, interrupt)
	case "turn/steer":
		var p struct {
			ExpectedTurnID string `json:"expectedTurnId"`
			Input          []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		_ = json.Unmarshal(m.Params, &p)
		f.mu.Lock()
		running := f.running
		f.mu.Unlock()
		if running == "" || p.ExpectedTurnID != running || len(p.Input) == 0 {
			f.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "no active turn to steer"}})
			return
		}
		f.reply(m.ID, map[string]any{"turnId": running})
		f.item("item/completed", map[string]any{"type": "agentMessage", "id": "steer-1", "text": "Noted: " + p.Input[0].Text})
	case "turn/interrupt":
		f.mu.Lock()
		if f.interrupt != nil {
			close(f.interrupt)
			f.interrupt = nil
		}
		f.mu.Unlock()
		f.reply(m.ID, map[string]any{})
	default:
		f.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "unknown variant `" + m.Method + "`"}})
	}
}

// models are what the fake's model/list reports, over two pages: gpt-fake
// (the default) on the first, gpt-fake-mini on the second.
var models = []map[string]any{
	fakeModel("gpt-fake", "GPT Fake", true, "medium", "low", "medium", "high"),
	fakeModel("gpt-fake-mini", "GPT Fake Mini", false, "low", "low", "medium"),
}

func fakeModel(id, name string, isDefault bool, defaultEffort string, efforts ...string) map[string]any {
	options := make([]any, len(efforts))
	for i, e := range efforts {
		options[i] = map[string]any{"reasoningEffort": e, "description": e}
	}
	return map[string]any{
		"id": id, "model": id, "displayName": name, "description": name, "hidden": false, "isDefault": isDefault,
		"defaultReasoningEffort": defaultEffort, "supportedReasoningEfforts": options, "supportsPersonality": false,
	}
}

func (f *fake) listModels(m message) {
	var p struct {
		Cursor string `json:"cursor"`
	}
	_ = json.Unmarshal(m.Params, &p)
	if f.opts.ModelCursor != "" {
		f.reply(m.ID, map[string]any{"data": models[:1], "nextCursor": f.opts.ModelCursor})
		return
	}
	if p.Cursor == "page-2" {
		f.reply(m.ID, map[string]any{"data": models[1:], "nextCursor": nil})
		return
	}
	f.reply(m.ID, map[string]any{"data": models[:1], "nextCursor": "page-2"})
}

func (f *fake) login(m message) {
	var p struct {
		Type   string `json:"type"`
		APIKey string `json:"apiKey"`
	}
	_ = json.Unmarshal(m.Params, &p)
	if p.Type == "apiKey" { // Codex stores the key and replies at once
		_ = os.WriteFile(f.opts.StateFile, []byte("apikey:"+p.APIKey), 0o600)
		f.reply(m.ID, map[string]any{"type": "apiKey"})
		f.notify("account/login/completed", map[string]any{"loginId": nil, "success": true, "error": nil})
		return
	}
	id := fmt.Sprintf("login-%d", os.Getpid()) // unique, as Codex's are
	login := map[string]any{"type": p.Type, "loginId": id}
	if p.Type == "chatgptDeviceCode" {
		login["verificationUrl"], login["userCode"] = "https://auth.example.test/device", "ABCD-1234"
	} else {
		login["authUrl"] = "https://auth.example.test/login"
	}
	f.reply(m.ID, login)
	if f.opts.LoginPending {
		return
	}
	done := map[string]any{"loginId": id, "success": f.opts.LoginError == "", "error": nil}
	if f.opts.LoginError != "" {
		done["error"] = f.opts.LoginError
	} else {
		_ = os.WriteFile(f.opts.StateFile, []byte("signed-in"), 0o600)
	}
	f.notify("account/login/completed", done)
}

func (f *fake) item(event string, item map[string]any) {
	f.notify(event, map[string]any{"threadId": f.thread, "turnId": "t", "item": item, "startedAtMs": 1, "completedAtMs": 1})
}

func (f *fake) message(text string) {
	f.item("item/started", map[string]any{"type": "agentMessage", "id": "msg-1", "text": ""})
	half := len(text) / 2
	for _, part := range []string{text[:half], text[half:]} {
		f.notify("item/agentMessage/delta", map[string]any{"threadId": f.thread, "turnId": "t", "itemId": "msg-1", "delta": part})
	}
	f.item("item/completed", map[string]any{"type": "agentMessage", "id": "msg-1", "text": text})
}

func (f *fake) complete(turn, status, errMessage string) {
	f.mu.Lock()
	f.running = ""
	f.mu.Unlock()
	t := map[string]any{"id": turn, "status": status, "items": []any{}}
	if errMessage != "" {
		t["error"] = map[string]any{"message": errMessage}
	}
	f.notify("turn/completed", map[string]any{"threadId": f.thread, "turn": t})
}

func usage(input, cached, output int) map[string]any {
	return map[string]any{"inputTokens": input, "cachedInputTokens": cached, "outputTokens": output,
		"reasoningOutputTokens": 0, "totalTokens": input + output}
}

// tokens reports a model request's usage and the thread's total.
func (f *fake) tokens(turn string, last, total map[string]any) {
	f.notify("thread/tokenUsage/updated", map[string]any{"threadId": f.thread, "turnId": turn,
		"tokenUsage": map[string]any{"last": last, "total": total, "modelContextWindow": 200000}})
}

func decision(result json.RawMessage) string {
	var d struct {
		Decision string `json:"decision"`
	}
	_ = json.Unmarshal(result, &d)
	return d.Decision
}

func (f *fake) runTurn(turn, prompt, cwd string, interrupt <-chan struct{}) {
	f.notify("turn/started", map[string]any{"threadId": f.thread, "turn": map[string]any{"id": turn, "status": "inProgress", "items": []any{}}})
	f.item("item/completed", map[string]any{"type": "reasoning", "id": "r-1", "summary": []string{"Planning the change"}})
	switch {
	case strings.HasPrefix(prompt, "echo:"): // replies with the rest of the prompt
		f.message(strings.TrimPrefix(prompt, "echo:"))
	case strings.Contains(prompt, "touch:"): // writes the file named after it into the worktree
		name := strings.Fields(prompt[strings.Index(prompt, "touch:")+len("touch:"):])[0]
		if err := os.WriteFile(filepath.Join(cwd, name), []byte("written by fake codex\n"), 0o644); err != nil {
			f.message("could not write " + name)
		} else {
			f.message("Wrote " + name + ".")
		}
	case strings.Contains(prompt, "narrate"):
		// Reasoning and command output stream before their items complete.
		f.notify("item/reasoning/summaryTextDelta", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "r-2", "delta": "Look", "summaryIndex": 0})
		f.notify("item/reasoning/summaryPartAdded", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "r-2", "summaryIndex": 1})
		f.notify("item/reasoning/summaryTextDelta", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "r-2", "delta": "Test", "summaryIndex": 1})
		f.item("item/completed", map[string]any{"type": "reasoning", "id": "r-2", "summary": []string{"Look", "Test"}})
		command := map[string]any{"type": "commandExecution", "id": "cmd-1", "command": "go version", "cwd": cwd, "status": "inProgress", "commandActions": []any{}}
		f.item("item/started", command)
		f.notify("item/commandExecution/outputDelta", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "cmd-1", "delta": "go1\n"})
		command["status"], command["exitCode"], command["durationMs"], command["aggregatedOutput"] = "completed", 0, 1, "go1\n"
		f.item("item/completed", command)
		f.message("Done.")
	case strings.Contains(prompt, "crash"):
		f.notify("item/agentMessage/delta", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "msg-1", "delta": "Start"})
		time.Sleep(50 * time.Millisecond)
		os.Exit(3)
	case strings.Contains(prompt, "stall"):
		f.message("Working.")
		select {} // never completes, even when interrupted
	case strings.Contains(prompt, "wait"):
		f.message("Working.")
		<-interrupt
		f.complete(turn, "interrupted", "")
		return
	case strings.Contains(prompt, "fail"):
		f.notify("error", map[string]any{"threadId": f.thread, "turnId": turn, "willRetry": false, "error": map[string]any{"message": "model unavailable"}})
		f.complete(turn, "failed", "model unavailable")
		return
	case strings.Contains(prompt, "resolve"):
		command := map[string]any{"type": "commandExecution", "id": "cmd-1", "command": "curl example.test", "cwd": cwd, "status": "inProgress", "commandActions": []any{}}
		f.item("item/started", command)
		go f.ask("item/commandExecution/requestApproval", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "cmd-1", "command": "curl example.test", "cwd": cwd, "startedAtMs": 1})
		time.Sleep(100 * time.Millisecond)
		f.mu.Lock()
		var pending string
		for id := range f.waiting {
			pending = id
		}
		f.mu.Unlock()
		f.notify("serverRequest/resolved", map[string]any{"threadId": f.thread, "requestId": json.RawMessage(pending)})
		f.complete(turn, "completed", "")
		return
	case strings.Contains(prompt, "run"):
		command := map[string]any{"type": "commandExecution", "id": "cmd-1", "command": "go test ./...", "cwd": cwd, "status": "inProgress", "commandActions": []any{}}
		f.item("item/started", command)
		_, result := f.ask("item/commandExecution/requestApproval", map[string]any{
			"threadId": f.thread, "turnId": turn, "itemId": "cmd-1", "command": "go test ./...", "cwd": cwd,
			"reason": "run the tests", "startedAtMs": 1,
		})
		switch decision(result) {
		case "accept":
			command["status"], command["exitCode"], command["durationMs"], command["aggregatedOutput"] = "completed", 0, 12, "ok  \texample\t0.01s\n"
			f.item("item/completed", command)
			f.message("Tests pass.")
		case "cancel":
			f.complete(turn, "interrupted", "")
			return
		default:
			command["status"] = "declined"
			f.item("item/completed", command)
			f.message("Skipped the tests.")
		}
	case strings.Contains(prompt, "edit"):
		change := map[string]any{"type": "fileChange", "id": "fc-1", "status": "inProgress", "changes": []any{
			map[string]any{"path": "main.go", "kind": map[string]any{"type": "update"}, "diff": "@@ -1 +1 @@\n-old\n+new\n"},
		}}
		f.item("item/started", change)
		_, result := f.ask("item/fileChange/requestApproval", map[string]any{
			"threadId": f.thread, "turnId": turn, "itemId": "fc-1", "reason": "update main.go", "startedAtMs": 1,
		})
		change["status"] = "declined"
		if decision(result) == "accept" {
			change["status"] = "completed"
		}
		f.item("item/completed", change)
	default:
		f.message("Hello from fake codex.")
		f.item("item/completed", map[string]any{"type": "webSearch", "id": "ws-1", "query": "golang worktrees"})
		// Two model requests, on a thread that had used 1000/800/50 tokens
		// before this turn: the turn used 150 input (30 cached), 15 output.
		f.tokens(turn, usage(100, 20, 10), usage(1100, 820, 60))
		f.tokens(turn, usage(50, 10, 5), usage(1150, 830, 65))
	}
	f.complete(turn, "completed", "")
}
