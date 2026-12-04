package transcript

import (
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

const fakeToken = "ghp_FAKE0123456789abcdefghijklmnopqrst"

func TestForExportRedactsSecretsAndCanDropToolOutput(t *testing.T) {
	command := store.Event{Type: "command", Data: []byte(`{"command":"env","status":"completed","exit_code":0,` +
		`"output":"HOME=/home/me\nGITHUB_TOKEN=` + fakeToken + `\n\u001b[31mred\u001b[0m"}`)}
	e, err := ForExport(command, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(e.Data); strings.Contains(got, fakeToken) || !strings.Contains(got, `GITHUB_TOKEN=[redacted]`) ||
		!strings.Contains(got, "HOME=/home/me") || strings.Contains(got, `\u001b`) {
		t.Fatalf("exported data: %s", got)
	}
	e, err = ForExport(command, false)
	if err != nil || strings.Contains(string(e.Data), "output") || !strings.Contains(string(e.Data), `"command":"env"`) {
		t.Fatalf("without tool output: %s %v", e.Data, err)
	}
	nested := store.Event{Type: "file_change", Data: []byte(`{"changes":[{"path":"` + fakeToken + `.txt","kind":"add"}]}`)}
	if e, err := ForExport(nested, true); err != nil || strings.Contains(string(e.Data), fakeToken) {
		t.Fatalf("nested strings: %s %v", e.Data, err)
	}
	if _, err := ForExport(store.Event{Data: []byte(`{`)}, true); err == nil {
		t.Fatal("bad payload exported")
	}
}

func TestMarkdownRendersAConversation(t *testing.T) {
	at := time.Date(2026, 10, 9, 13, 4, 0, 0, time.Local)
	var events []store.Event
	for _, e := range []struct{ typ, data string }{
		{"turn.started", `{"prompt":"fix the login"}`},
		{"reasoning", `{"text":"Planning\nthe change"}`},
		{"command.started", `{"command":"go test"}`},
		{"command", `{"command":"go test","status":"completed","exit_code":1,"output":"has ` + "```" + ` fences\n"}`},
		{"file_change", `{"status":"completed","changes":[{"path":"login.go","kind":"update"}]}`},
		{"approval", `{"approval_id":3,"kind":"command","detail":"curl x","reason":"fetch"}`},
		{"approval.decided", `{"approval_id":3,"state":"declined"}`},
		{"message", `{"text":"Done.\n"}`},
		{"turn.completed", `{"state":"failed","error":"boom"}`},
	} {
		events = append(events, store.Event{Type: e.typ, At: at, Data: []byte(e.data)})
	}
	var b strings.Builder
	if err := Markdown(&b, ExportHeader{TaskID: 3, Title: "Fix login", Project: "narby", Provider: "codex", Exported: at}, events); err != nil {
		t.Fatal(err)
	}
	want := "# Task 3: Fix login\n\nRepo: narby · Provider: codex · Exported 2026-10-09 13:04:00\n" +
		"\n## › 2026-10-09 13:04:00\n\nfix the login\n" +
		"\n> Planning\n> the change\n" +
		"\n```sh\n$ go test\n```\nexit 1\n" +
		"\n````text\nhas ``` fences\n````\n" +
		"\n- changed `login.go` (update)\n" +
		"\n**Approval 3 requested** (command): curl x\n\nBecause: fetch\n" +
		"\nApproval 3 declined.\n" +
		"\nDone.\n" +
		"\n*Turn failed: boom*\n"
	if b.String() != want {
		t.Fatalf("markdown:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	if err := Markdown(&b, ExportHeader{TaskID: 4, Title: "New"}, nil); err != nil || !strings.Contains(b.String(), "Provider: none yet") ||
		!strings.HasSuffix(b.String(), "\nNo conversation yet.\n") {
		t.Fatalf("empty: %q %v", b.String(), err)
	}
}
