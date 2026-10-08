// Package codextest is a scripted stand-in for `codex app-server`, so tests
// never start the real Codex or make inference requests. The fake is the test
// binary itself, re-executed: a package's TestMain must call Main first.
package codextest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const marker = "suki-fake-codex"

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

// SignIn marks the fake's state file as signed in.
func SignIn(t testing.TB, stateFile string) {
	if err := os.WriteFile(stateFile, []byte("signed-in"), 0o600); err != nil {
		t.Fatal(err)
	}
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
	serve(opts)
	os.Exit(0)
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func serve(opts Options) {
	out := json.NewEncoder(os.Stdout)
	send := func(v map[string]any) { _ = out.Encode(v) }
	reply := func(id json.RawMessage, result any) { send(map[string]any{"id": id, "result": result}) }
	notify := func(method string, params any) {
		send(map[string]any{"method": method, "params": params, "emittedAtMs": 1})
	}
	signedIn := func() bool {
		data, _ := os.ReadFile(opts.StateFile)
		return string(data) == "signed-in"
	}

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 16<<20)
	for in.Scan() {
		var req request
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue // notifications, and replies to requests the fake never sends
		}
		// Like the real server, interleave unrelated notifications.
		notify("remoteControl/status/changed", map[string]any{"status": "disabled"})
		switch req.Method {
		case "initialize":
			reply(req.ID, map[string]any{
				"userAgent": "suki/" + opts.Version + " (fake)", "codexHome": filepath.Dir(opts.StateFile),
				"platformFamily": "test", "platformOs": "test",
			})
		case "account/read":
			var account any
			if signedIn() {
				account = map[string]any{"type": "chatgpt", "email": "dev@example.test", "planType": "plus"}
			}
			reply(req.ID, map[string]any{"account": account, "requiresOpenaiAuth": true})
		case "account/login/start":
			var p struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(req.Params, &p)
			id := fmt.Sprintf("login-%d", os.Getpid()) // unique, as Codex's are
			login := map[string]any{"type": p.Type, "loginId": id}
			if p.Type == "chatgptDeviceCode" {
				login["verificationUrl"], login["userCode"] = "https://auth.example.test/device", "ABCD-1234"
			} else {
				login["authUrl"] = "https://auth.example.test/login"
			}
			reply(req.ID, login)
			if opts.LoginPending {
				continue
			}
			done := map[string]any{"loginId": id, "success": opts.LoginError == "", "error": nil}
			if opts.LoginError != "" {
				done["error"] = opts.LoginError
			} else {
				_ = os.WriteFile(opts.StateFile, []byte("signed-in"), 0o600)
			}
			notify("account/login/completed", done)
		case "account/logout":
			_ = os.Remove(opts.StateFile)
			reply(req.ID, map[string]any{})
		default:
			send(map[string]any{"id": req.ID, "error": map[string]any{"code": -32600, "message": "unknown variant `" + req.Method + "`"}})
		}
	}
}
