package cli

import (
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/store"
)

func TestPlanCommands(t *testing.T) {
	activeTask(t)
	if _, _, err := execute("plan", "show", "1"); err == nil || !strings.Contains(err.Error(), "narby plan start 1") {
		t.Fatalf("show with no plan: %v", err)
	}
	out, _, err := execute("plan", "start", "1")
	if err != nil || !strings.HasPrefix(out, "Task 1 is in plan mode") {
		t.Fatalf("start: %v %q", err, out)
	}
	if out, _, err := execute("plan", "show", "1"); err != nil || !strings.Contains(out, "No plan proposed yet") {
		t.Fatalf("show before a turn: %v %q", err, out)
	}
	out, _, err = execute("chat", "1", "how would you fix it?")
	if err != nil || !strings.Contains(out, "plan mode: read-only") {
		t.Fatalf("plan turn: %v\n%s", err, out)
	}
	out, _, err = execute("plan", "show", "1")
	planID := store.PlanID("Hello from fake codex.")
	if err != nil || out != "Task 1 plan: plan mode (read-only turns); not approved\n\nHello from fake codex.\n\n"+
		"Plan "+planID+". Approve it with `narby plan approve 1 "+planID+"`.\n" {
		t.Fatalf("show: %v %q", err, out)
	}
	if _, _, err := execute("plan", "approve", "1", "p000000000000"); err == nil || !strings.Contains(err.Error(), "read it with `narby plan show 1`") {
		t.Fatalf("approve another plan: %v", err)
	}
	if out, _, err := execute("plan", "approve", "1", planID); err != nil || !strings.HasPrefix(out, "Approved the plan for task 1") {
		t.Fatalf("approve: %v %q", err, out)
	}
	out, _, err = execute("chat", "1", "go ahead")
	if err != nil || !strings.Contains(out, "The user approved this plan") || strings.Contains(out, "plan mode: read-only") {
		t.Fatalf("work turn: %v\n%s", err, out)
	}
	if out, _, err := execute("plan", "cancel", "1"); err != nil || !strings.Contains(out, "no longer in plan mode") {
		t.Fatalf("cancel: %v %q", err, out)
	}
}

func TestPersonalityCommands(t *testing.T) {
	activeTask(t)
	if out, _, err := execute("personality", "list"); err != nil || !strings.HasPrefix(out, "No personalities.") {
		t.Fatalf("empty list: %v %q", err, out)
	}
	if out, err := executeWithInput("Answer in one sentence.\nNo lists.\n", "personality", "add", "terse", "-"); err != nil || !strings.HasPrefix(out, "Saved personality terse") {
		t.Fatalf("add: %v %q", err, out)
	}
	if out, _, err := execute("personality", "list"); err != nil || !strings.Contains(out, "terse  Answer in one sentence.") {
		t.Fatalf("list: %v %q", err, out)
	}
	if out, _, err := execute("personality", "show", "terse"); err != nil || out != "Answer in one sentence.\nNo lists.\n" {
		t.Fatalf("show: %v %q", err, out)
	}
	if out, _, err := execute("task", "set", "1", "--personality", "terse"); err != nil || !strings.Contains(out, "personality terse") {
		t.Fatalf("set: %v %q", err, out)
	}
	if out, _, err := execute("personality", "rm", "terse"); err != nil || !strings.HasPrefix(out, "Removed personality terse") {
		t.Fatalf("rm: %v %q", err, out)
	}
	if _, _, err := execute("personality", "add", "Bad Name", "x"); err == nil {
		t.Fatal("added a personality with an invalid name")
	}
}

func TestTaskInstructionsCommand(t *testing.T) {
	activeTask(t)
	out, _, err := execute("task", "instructions", "1")
	if err != nil || !strings.Contains(out, "Task 1 (codex)") || !strings.Contains(out, "No instruction files in the worktree.") ||
		!strings.Contains(out, "· Codex reads these files itself") {
		t.Fatalf("instructions: %v\n%s", err, out)
	}
}
