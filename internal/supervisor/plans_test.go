package supervisor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/store"
)

// startedTask serves a fake Codex logging to log and returns an active task
// in a repository whose AGENTS.md says agentsMD ("" for none).
func plannedTask(t *testing.T, dir, log, agentsMD string) int64 {
	t.Helper()
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{LogFile: log}))
	repo := newRepo(t, "")
	if agentsMD != "" {
		must(t, os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte(agentsMD), 0o644))
		for _, args := range [][]string{{"add", "AGENTS.md"}, {"commit", "-q", "-m", "instructions"}} {
			if _, err := git.Run(context.Background(), repo, git.DefaultTimeout, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &project))
	var task TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Fix"}, &task))
	must(t, call(t, dir, "task.start", taskStartParams{ID: task.ID}, &task))
	return task.ID
}

// lastTurnStart is the params of the latest turn/start Codex received.
func lastTurnStart(t *testing.T, log string) map[string]any {
	t.Helper()
	var asked map[string]any
	for _, l := range codextest.ReadLog(t, log) {
		if l.Method == "turn/start" {
			must(t, json.Unmarshal(l.Params, &asked))
		}
	}
	return asked
}

func TestPlanModeProposesThenApprovedPlanIsCarriedOut(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	id := plannedTask(t, dir, log, "")

	if err := call(t, dir, "plan.show", taskParams{Task: id}, nil); errCode(err) != "not_found" {
		t.Fatalf("show with no plan: %v", err)
	}
	approve := func(planID string, out any) error {
		return call(t, dir, "plan.approve", planApproveParams{Task: id, ID: planID}, out)
	}
	if err := approve("p0", nil); errCode(err) != "not_found" {
		t.Fatalf("approve with no plan: %v", err)
	}
	var plan store.Plan
	must(t, call(t, dir, "plan.start", taskParams{Task: id}, &plan))
	if plan.State != "planning" || plan.Text != "" {
		t.Fatalf("started: %+v", plan)
	}
	if err := approve("p0", nil); errCode(err) != "conflict" || !strings.Contains(err.Error(), "no proposed plan") {
		t.Fatalf("approve before a proposal: %v", err)
	}

	planTurn := func(text string) {
		t.Helper()
		must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: text}, nil))
		if out := latestTurn(t, dir, id); !strings.Contains(out, "turn.completed") {
			t.Fatalf("plan turn: %s", out)
		}
	}
	planTurn("how would you fix it?")
	if asked := lastTurnStart(t, log); asked["approvalPolicy"] != "untrusted" || asked["sandboxPolicy"].(map[string]any)["type"] != "readOnly" {
		t.Fatalf("plan turn/start: %v", asked)
	}
	must(t, call(t, dir, "plan.show", taskParams{Task: id}, &plan))
	if plan.State != "planning" || plan.Text != "Hello from fake codex." || plan.ID != store.PlanID(plan.Text) {
		t.Fatalf("proposed: %+v", plan)
	}

	// Another plan turn proposes a different plan after the user read the
	// first: approving the plan they read is refused.
	read := plan.ID
	planTurn("run the tests")
	if err := approve("", nil); errCode(err) != "bad_request" {
		t.Fatalf("approve without an id: %v", err)
	}
	if err := approve(read, nil); errCode(err) != "conflict" || !strings.Contains(err.Error(), store.PlanID("Skipped the tests.")) {
		t.Fatalf("approved a plan that was replaced: %v", err)
	}
	planTurn("how would you fix it?")

	must(t, approve(read, &plan))
	if plan.State != "approved" || plan.ApprovedAt == nil || plan.Text != "Hello from fake codex." {
		t.Fatalf("approved: %+v", plan)
	}
	workTurn := func(text string) {
		t.Helper()
		must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: text}, nil))
		if out := latestTurn(t, dir, id); !strings.Contains(out, "turn.completed") {
			t.Fatalf("work turn: %s", out)
		}
		asked := lastTurnStart(t, log)
		got := asked["input"].([]any)[0].(map[string]any)["text"].(string)
		if asked["approvalPolicy"] != "on-request" || !strings.Contains(got, "approved this plan") ||
			!strings.Contains(got, "Hello from fake codex.") || !strings.HasSuffix(got, text) {
			t.Fatalf("work turn/start: %v", asked)
		}
	}
	// A work turn that fails leaves the plan approved, so the next is given it too.
	workTurn("go ahead, but fail")
	workTurn("go ahead")
	// The plan is recorded as given once the turn has ended and been torn down.
	deadline := time.Now().Add(5 * time.Second)
	for must(t, call(t, dir, "plan.show", taskParams{Task: id}, &plan)); plan.State != "done"; must(t, call(t, dir, "plan.show", taskParams{Task: id}, &plan)) {
		if time.Now().After(deadline) {
			t.Fatalf("after the work turn: %+v", plan)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := approve(read, nil); errCode(err) != "conflict" {
		t.Fatalf("approved twice: %v", err)
	}
	must(t, call(t, dir, "plan.cancel", taskParams{Task: id}, nil))
	if err := call(t, dir, "plan.cancel", taskParams{Task: id}, nil); errCode(err) != "not_found" {
		t.Fatalf("cancelled twice: %v", err)
	}
}

func TestPersonalityProfilesReachCodex(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	id := plannedTask(t, dir, log, "")

	for name, want := range map[string]string{"Terse": "bad_request", "a b": "bad_request", "x&calc": "bad_request", "": "bad_request"} {
		if err := call(t, dir, "personality.add", personalityParams{Name: name, Instructions: "x"}, nil); errCode(err) != want {
			t.Errorf("add %q: %v", name, err)
		}
	}
	if err := call(t, dir, "personality.add", personalityParams{Name: "terse", Instructions: "  "}, nil); errCode(err) != "bad_request" {
		t.Fatalf("empty instructions: %v", err)
	}
	var profile store.Personality
	must(t, call(t, dir, "personality.add", personalityParams{Name: "terse", Instructions: "Answer in one sentence."}, &profile))
	if err := call(t, dir, "personality.add", personalityParams{Name: "terse", Instructions: "x"}, nil); errCode(err) != "conflict" {
		t.Fatalf("duplicate: %v", err)
	}
	var list []store.Personality
	must(t, call(t, dir, "personality.list", nil, &list))
	if len(list) != 1 || list[0].Name != "terse" {
		t.Fatalf("list: %+v", list)
	}

	terse := "terse"
	var got TaskSettings
	must(t, call(t, dir, "task.settings.set", settingsSetParams{Task: id, Personality: &terse}, &got))
	if got.Personality != "terse" {
		t.Fatalf("set: %+v", got)
	}
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "hello"}, nil))
	if out := latestTurn(t, dir, id); !strings.Contains(out, "turn.completed") {
		t.Fatalf("turn: %s", out)
	}
	var developer string
	for _, l := range codextest.ReadLog(t, log) {
		if l.Method == "thread/start" {
			var p map[string]any
			must(t, json.Unmarshal(l.Params, &p))
			developer, _ = p["developerInstructions"].(string)
		}
	}
	if developer != "Answer in one sentence." {
		t.Fatalf("developer instructions: %q", developer)
	}

	// Removed, the profile no longer reaches Codex, which has no
	// personalities of its own: the turn is refused rather than ignoring it.
	must(t, call(t, dir, "personality.remove", personalityParams{Name: "terse"}, nil))
	turns := func() (n int) {
		for _, l := range codextest.ReadLog(t, log) {
			if l.Method == "turn/start" {
				n++
			}
		}
		return n
	}
	before := turns()
	missing := `personality profile "terse" not found`
	if err := call(t, dir, "turn.start", turnStartParams{Task: id, Text: "hello"}, nil); errCode(err) != "not_found" ||
		!strings.Contains(err.Error(), missing) {
		t.Fatalf("turn with a removed profile: %v", err)
	}
	if turns() != before {
		t.Fatal("a turn started with a personality that is no longer a profile")
	}
	if err := call(t, dir, "personality.show", personalityParams{Name: "terse"}, nil); errCode(err) != "not_found" {
		t.Fatalf("show removed: %v", err)
	}
	if err := call(t, dir, "task.settings.set", settingsSetParams{Task: id, Personality: &terse}, nil); errCode(err) != "not_found" ||
		!strings.Contains(err.Error(), missing) || strings.Contains(err.Error(), "does not offer") {
		t.Fatalf("set a removed profile: %v", err)
	}
}

func TestTaskInstructionsReportsAgentsMD(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	id := plannedTask(t, dir, log, "Run go test.") // no newline, which git may convert
	var got TaskInstructions
	must(t, call(t, dir, "task.instructions", taskParams{Task: id}, &got))
	if got.Provider != "codex" || len(got.Files) != 1 || got.Files[0].Path != "AGENTS.md" || got.Files[0].LoadedBy != "codex" ||
		got.Files[0].Bytes != 12 || len(got.Notes) == 0 {
		t.Fatalf("instructions: %+v", got)
	}
	must(t, call(t, dir, "turn.start", turnStartParams{Task: id, Text: "hello"}, nil))
	if out := latestTurn(t, dir, id); !strings.Contains(out, "notice Repository instructions: AGENTS.md (12 bytes, loaded by codex)") {
		t.Fatalf("turn: %s", out)
	}
}
