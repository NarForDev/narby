package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/suki/internal/codex/codextest"
	"github.com/NarForDev/suki/internal/store"
)

// activeTask serves a supervisor with the fake Codex and returns a started
// task's id ("1") in a fresh repository.
func activeTask(t *testing.T) {
	t.Helper()
	serveWithCodex(t, codextest.Options{})
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "--allow-empty", "-m", "initial"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	for _, args := range [][]string{{"repo", "add", repo}, {"task", "new", "1", "Fix login"}, {"task", "start", "1"}} {
		if _, _, err := execute(args...); err != nil {
			t.Fatalf("suki %v: %v", args, err)
		}
	}
}

func TestChatStreamsATurnAndShowsItAgain(t *testing.T) {
	activeTask(t)
	out, _, err := execute("chat", "1", "hello")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"› hello\n", "· Planning the change\n", "Hello from fake codex.\n", "webSearch golang worktrees", "✓ turn completed\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("chat output lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "Hello from fake codex.") != 1 {
		t.Fatalf("message printed twice:\n%s", out)
	}
	again, _, err := execute("chat", "1")
	if err != nil || !strings.Contains(again, "Hello from fake codex.") || strings.Contains(again, "delta") {
		t.Fatalf("attach: %v\n%s", err, again)
	}

	out, _, err = execute("chat", "1", "hello", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var last store.Event
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		if err := json.Unmarshal(scanner.Bytes(), &last); err != nil {
			t.Fatalf("not NDJSON: %q", scanner.Text())
		}
	}
	if last.Type != "turn.completed" || last.TaskID != 1 {
		t.Fatalf("last event: %+v", last)
	}
}

// chatInBackground runs `suki chat` and waits until an approval is pending.
func chatInBackground(t *testing.T, message string) <-chan string {
	t.Helper()
	done := make(chan string, 1)
	go func() {
		out, _, err := execute("chat", "1", message)
		if err != nil {
			out += "\nerror: " + err.Error()
		}
		done <- out
	}()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		out, _, err := execute("approvals", "--json")
		var pending []store.Approval
		if err == nil && json.Unmarshal([]byte(out), &pending) == nil && len(pending) == 1 {
			return done
		}
		if time.Now().After(deadline) {
			t.Fatal("no approval became pending")
		}
	}
}

func TestApproveAndDenyFromOtherCommands(t *testing.T) {
	activeTask(t)
	done := chatInBackground(t, "run the tests")
	if out, _, _ := execute("approvals"); !strings.Contains(out, "go test ./...") || !strings.Contains(out, "1 Fix login") {
		t.Fatalf("approvals:\n%s", out)
	}
	if out, _, err := execute("approve", "1"); err != nil || out != "Approved 1: go test ./...\n" {
		t.Fatalf("approve: %v %q", err, out)
	}
	out := <-done
	for _, want := range []string{"? Codex asks to run: go test ./...", "because: run the tests", "Answer with `suki approve 1` or `suki deny 1`.", "approval 1 accepted", "exit 0 in 12ms", "│ ok", "Tests pass.", "✓ turn completed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("chat output lacks %q:\n%s", want, out)
		}
	}
	if _, _, err := execute("approve", "1"); err == nil || !strings.Contains(err.Error(), "no longer pending") {
		t.Fatalf("approved twice: %v", err)
	}

	done = chatInBackground(t, "run them again")
	if out, _, err := execute("deny", "2", "--cancel-turn"); err != nil || !strings.HasPrefix(out, "Denied 2 (cancelled)") {
		t.Fatalf("deny: %v %q", err, out)
	}
	if out := <-done; !strings.Contains(out, "■ turn interrupted") || strings.Contains(out, "error:") {
		t.Fatalf("cancelled chat:\n%s", out)
	}
	if out, _, _ := execute("approvals"); out != "No approvals are waiting.\n" {
		t.Fatalf("approvals: %q", out)
	}
}

func TestFailedTurnIsAnError(t *testing.T) {
	activeTask(t)
	out, _, err := execute("chat", "1", "fail please")
	if err == nil || !strings.Contains(err.Error(), "model unavailable") || !strings.Contains(out, "✗ turn failed") {
		t.Fatalf("err %v, output:\n%s", err, out)
	}
}

func TestChatArguments(t *testing.T) {
	activeTask(t)
	for _, args := range [][]string{{"chat"}, {"chat", "abc"}, {"chat", "1", "--detach"}, {"chat", "1", "a", "b"}, {"approve"}, {"deny", "x"}} {
		if _, _, err := execute(args...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	out, _, err := execute("chat", "1", "hello", "--detach")
	if err != nil || !strings.HasPrefix(out, "Turn 1 started on task 1.") {
		t.Fatalf("detach: %v %q", err, out)
	}
}

func TestCleanRemovesTerminalControl(t *testing.T) {
	in := "\x1b[31mred\x1b[0m \x1b]0;evil title\x07ok\r\n\ttab\x07\u009b"
	if got := clean(in); got != "red ok\n\ttab" {
		t.Fatalf("clean = %q", got)
	}
	// A raw 8-bit CSI byte is invalid UTF-8: it is written as U+FFFD, never as itself.
	if got := clean("a\x9b[2Jb"); strings.Contains(got, "\x9b") {
		t.Fatalf("clean kept a raw CSI byte: %q", got)
	}
	// Trojan Source: an override that would display "admin" text reversed.
	if got := clean("if user != ‮admin⁦ {"); got != "if user != <U+202E>admin<U+2066> {" {
		t.Fatalf("clean kept bidi controls: %q", got)
	}
}

func TestInteractivePromptAnswersApproval(t *testing.T) {
	activeTask(t)
	done := chatInBackground(t, "run the tests")
	var out strings.Builder
	cmd := NewCommand("test-version")
	cmd.SetContext(context.Background())
	r := &renderer{cmd: cmd, version: "test-version", out: &out, interactive: true,
		in: bufio.NewReader(strings.NewReader("maybe\ny\n")), printed: map[string]string{}}
	ask := eventData{ApprovalID: 1, Kind: "command", Detail: "go test ./...", Cwd: "/wt", Reason: "run the tests"}
	if err := r.approval(ask); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "Allow? [y]es / [n]o / [c]ancel the turn: ") != 2 {
		t.Fatalf("prompt:\n%s", out.String())
	}
	if chat := <-done; !strings.Contains(chat, "approval 1 accepted") {
		t.Fatalf("chat:\n%s", chat)
	}
	// Replaying an answered approval shows it without asking.
	out.Reset()
	r.in = bufio.NewReader(strings.NewReader("n\n"))
	if err := r.approval(ask); err != nil || strings.Contains(out.String(), "Allow?") {
		t.Fatalf("asked again: %v\n%s", err, out.String())
	}
}

func TestStopEndsARunningTurn(t *testing.T) {
	activeTask(t)
	if _, _, err := execute("stop", "1"); err == nil || !strings.Contains(err.Error(), "no running turn") {
		t.Fatalf("stop with no turn: %v", err)
	}
	if _, _, err := execute("chat", "1", "wait for me", "--detach"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute("stop", "1"); err != nil || out != "Stopped task 1's turn.\n" {
		t.Fatalf("stop: %v %q", err, out)
	}
	if out, _, err := execute("chat", "1"); err != nil || !strings.Contains(out, "Working.") || !strings.Contains(out, "■ turn interrupted") {
		t.Fatalf("after stop: %v\n%s", err, out)
	}
}
