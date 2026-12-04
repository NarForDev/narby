package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/transcript"
)

// activeTask serves a supervisor with the fake Codex (and gh, a fakeGH, if
// given) and returns a started task's id ("1") in a fresh repository.
func activeTask(t *testing.T, gh ...string) {
	t.Helper()
	serveWithCodex(t, codextest.Options{}, gh...)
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
			t.Fatalf("narby %v: %v", args, err)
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

func TestChatJSONWritesLiveStepsOnlyWithPartial(t *testing.T) {
	activeTask(t)
	out, _, err := execute("chat", "1", "narrate", "--json")
	if err != nil || strings.Contains(out, `"reasoning.delta"`) || strings.Contains(out, `"output.delta"`) {
		t.Fatalf("without --partial: %v\n%s", err, out)
	}
	out, _, err = execute("chat", "1", "narrate again", "--json", "--partial")
	if err != nil || !strings.Contains(out, `"reasoning.delta"`) || !strings.Contains(out, `"output.delta"`) {
		t.Fatalf("with --partial: %v\n%s", err, out)
	}
	if _, _, err := execute("chat", "1", "hi", "--partial"); ExitCode(err) != ExitUsage {
		t.Fatalf("--partial without --json: %v", err)
	}
}

// chatInBackground runs `narby chat` and waits until an approval is pending.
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
	for _, want := range []string{"? The agent asks to run: go test ./...", "because: run the tests", "Answer with `narby approve 1` or `narby deny 1`.", "approval 1 accepted", "exit 0 in 12ms", "│ ok", "Tests pass.", "✓ turn completed"} {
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

func TestFollowRetriesLagsThatMakeProgress(t *testing.T) {
	follow := func(lags, stored int) (calls int, err error) {
		real := followStream
		t.Cleanup(func() { followStream = real })
		seq := int64(0)
		followStream = func(_ *cobra.Command, _, _ string, params any, onEvent func(json.RawMessage) error) error {
			calls++
			if after := params.(map[string]int64)["after"]; after != seq {
				return fmt.Errorf("resumed after %d, want %d", after, seq)
			}
			for range stored {
				seq++
				if err := onEvent(json.RawMessage(fmt.Sprintf(`{"seq":%d,"type":"notice","data":{}}`, seq))); err != nil {
					return err
				}
			}
			if calls <= lags {
				return ipc.Errorf("lagged", "too slow")
			}
			return nil
		}
		r := &renderer{json: true, out: &strings.Builder{}, printed: map[string]string{}}
		return calls, r.follow(1, 0)
	}
	// A long turn that lags often but keeps receiving events is followed to the end.
	if calls, err := follow(8, 1); err != nil || calls != 9 {
		t.Fatalf("lags with progress: %d calls, %v", calls, err)
	}
	// Lags in a row with nothing received give up.
	if calls, err := follow(8, 0); errCode(err) != "lagged" || calls != 5 {
		t.Fatalf("lags without progress: %d calls, %v", calls, err)
	}
}

func errCode(err error) string {
	if e, ok := err.(*ipc.Error); ok {
		return e.Code
	}
	return ""
}

func TestApprovalsShowTheWholeRequest(t *testing.T) {
	long := "go test ./... -run '" + strings.Repeat("TestSomethingQuiteLong|", 8) + "TheEnd'"
	var b strings.Builder
	err := printApprovals(&b, []store.Approval{{ID: 3, TaskID: 1, TaskTitle: "Fix\x1b[2J login", Kind: "command", Detail: long, Cwd: "/wt", Reason: "run the tests", CreatedAt: time.Now()}})
	out := b.String()
	if err != nil || !strings.HasPrefix(out, "Approval 3: task 1 Fix login, command, waiting ") ||
		!strings.Contains(strings.ReplaceAll(out, "\n  ", ""), long) ||
		!strings.Contains(out, "  in /wt\n  because: run the tests\n") {
		t.Fatalf("approvals: %v\n%s", err, out)
	}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n")[1:] {
		if len(line) > 80 {
			t.Fatalf("line not wrapped: %q", line)
		}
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

func TestInteractivePromptAnswersApproval(t *testing.T) {
	activeTask(t)
	done := chatInBackground(t, "run the tests")
	var out strings.Builder
	cmd := NewCommand("test-version")
	cmd.SetContext(context.Background())
	r := &renderer{cmd: cmd, version: "test-version", out: &out, interactive: true,
		in: bufio.NewReader(strings.NewReader("maybe\ny\n")), printed: map[string]string{}}
	ask := transcript.Data{ApprovalID: 1, Kind: "command", Detail: "go test ./...", Cwd: "/wt", Reason: "run the tests"}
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

func TestSteerAndQueueCommands(t *testing.T) {
	activeTask(t)
	if _, _, err := execute("chat", "1", "wait for me", "--detach"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute("steer", "1", "focus on tests"); err != nil || out != "Added to the running turn.\n" {
		t.Fatalf("steer: %v %q", err, out)
	}
	if out, _, err := execute("chat", "1", "later", "--queue"); err != nil || !strings.HasPrefix(out, "Queued for task 1;") {
		t.Fatalf("queue: %v %q", err, out)
	}
	if out, _, err := execute("queue", "1"); err != nil || out != "1. later\n" {
		t.Fatalf("queue list: %v %q", err, out)
	}
	if _, _, err := execute("queue", "1", "--clear", "--send"); err == nil {
		t.Fatal("--clear with --send accepted")
	}
	if _, _, err := execute("stop", "1"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute("chat", "1"); err != nil || !strings.Contains(out, "› focus on tests (added to the running turn)") || !strings.Contains(out, "⧗ queued: later") {
		t.Fatalf("stopped turn: %v\n%s", err, out)
	}
	if _, _, err := execute("queue", "1", "--send"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute("chat", "1"); err != nil || !strings.HasPrefix(out, "› later\n") {
		t.Fatalf("sent turn: %v\n%s", err, out)
	}
	if out, _, err := execute("queue", "1"); err != nil || out != "Nothing is queued.\n" {
		t.Fatalf("empty queue: %v %q", err, out)
	}
}
