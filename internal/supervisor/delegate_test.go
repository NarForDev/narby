package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/store"
)

func TestParseDelegation(t *testing.T) {
	block := func(json string) string { return "1. Do it.\n\n```narby-delegate\n" + json + "\n```\n" }
	if specs, err := parseDelegation("1. Just a plan."); err != nil || specs != nil {
		t.Fatalf("no block: %v %v", specs, err)
	}
	specs, err := parseDelegation(block(`[{"title":" api ","provider":"codex","model":"","instructions":" Add the endpoint "}]`))
	if err != nil || len(specs) != 1 || specs[0].Title != "api" || specs[0].Instructions != "Add the endpoint" {
		t.Fatalf("parsed: %+v %v", specs, err)
	}
	many := make([]string, maxChildren+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"title":"t%d","provider":"codex","instructions":"x"}`, i)
	}
	for name, bad := range map[string]string{
		"not json":      block(`[{"title":`),
		"empty":         block(`[]`),
		"too many":      block("[" + strings.Join(many, ",") + "]"),
		"no title":      block(`[{"title":"","provider":"codex","instructions":"x"}]`),
		"no work":       block(`[{"title":"a","provider":"codex","instructions":""}]`),
		"provider":      block(`[{"title":"a","provider":"gemini","instructions":"x"}]`),
		"unknown field": block(`[{"title":"a","provider":"codex","instructions":"x","sandbox":"off"}]`),
		"bad model":     block(`[{"title":"a","provider":"codex","model":"a b","instructions":"x"}]`),
	} {
		if _, err := parseDelegation(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDelegationRunsChildrenAndReportsToTheLead(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	lead := plannedTask(t, dir, log, "")

	var view LeadView
	must(t, call(t, dir, "delegate.set", delegateSetParams{Task: lead, On: true}, &view))
	if !view.Lead {
		t.Fatalf("lead: %+v", view)
	}
	must(t, call(t, dir, "plan.start", taskParams{Task: lead}, nil))
	plan := "echo:1. Split the work.\n\n```narby-delegate\n[" +
		`{"title":"part a","provider":"codex","model":"","instructions":"touch:a.txt"},` +
		`{"title":"part b","provider":"codex","model":"","instructions":"touch:b.txt"}` + "]\n```"
	must(t, call(t, dir, "turn.start", turnStartParams{Task: lead, Text: plan}, nil))
	latestTurn(t, dir, lead)
	if developer := lastDeveloper(t, log); !strings.Contains(developer, "Delegation: this task may hand parts") {
		t.Fatalf("a lead's plan turn was not told how to delegate: %q", developer)
	}

	var proposed store.Plan
	must(t, call(t, dir, "plan.show", taskParams{Task: lead}, &proposed))
	var approved ApprovedPlan
	must(t, call(t, dir, "plan.approve", planApproveParams{Task: lead, ID: proposed.ID}, &approved))
	if len(approved.Delegated) != 2 {
		t.Fatalf("delegated: %+v", approved)
	}

	// Both children run, are committed, and the lead gets their reports.
	deadline := time.Now().Add(60 * time.Second)
	for {
		must(t, call(t, dir, "delegate.list", taskParams{Task: lead}, &view))
		if len(view.Children) == 2 && view.Children[0].Reported && view.Children[1].Reported {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("delegations did not finish: %+v", view.Children)
		}
		time.Sleep(100 * time.Millisecond)
	}
	for i, c := range view.Children {
		if c.State != "completed" || !strings.Contains(c.Result, "Committed as") {
			t.Fatalf("child %d: %+v", i, c)
		}
		branch, err := git.Run(context.Background(), dir, git.DefaultTimeout, "-C", projectRoot(t, dir, lead), "log", "-1", "--name-only", "--format=%s", "narby/"+fmt.Sprint(c.TaskID)+"-part-"+string(rune('a'+i)))
		if err != nil || !strings.Contains(branch, fmt.Sprintf("delegated by task %d", lead)) || !strings.Contains(branch, string(rune('a'+i))+".txt") {
			t.Fatalf("child %d's branch: %q %v", i, branch, err)
		}
	}
	waitFor(t, func() bool {
		started := lastTurnStart(t, log)
		input, _ := json.Marshal(started["input"])
		return strings.Contains(string(input), "Your delegated tasks have ended") && strings.Contains(string(input), "The user approved this plan")
	})

	// A delegated task cannot lead.
	if err := call(t, dir, "delegate.set", delegateSetParams{Task: approved.Delegated[0], On: true}, nil); errCode(err) != "conflict" {
		t.Fatalf("child as lead: %v", err)
	}
}

func TestBadDelegationBlockIsNotApproved(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	lead := plannedTask(t, dir, log, "")
	must(t, call(t, dir, "delegate.set", delegateSetParams{Task: lead, On: true}, nil))
	must(t, call(t, dir, "plan.start", taskParams{Task: lead}, nil))
	must(t, call(t, dir, "turn.start", turnStartParams{Task: lead, Text: "echo:Plan\n```narby-delegate\n[{\"title\":\"a\"}]\n```"}, nil))
	latestTurn(t, dir, lead)
	var proposed store.Plan
	must(t, call(t, dir, "plan.show", taskParams{Task: lead}, &proposed))
	if err := call(t, dir, "plan.approve", planApproveParams{Task: lead, ID: proposed.ID}, nil); errCode(err) != "conflict" ||
		!strings.Contains(err.Error(), "instructions") {
		t.Fatalf("approve: %v", err)
	}
	must(t, call(t, dir, "plan.show", taskParams{Task: lead}, &proposed))
	if proposed.State != "planning" {
		t.Fatalf("a refused plan was approved: %+v", proposed)
	}
}

// lastDeveloper is the developer instructions of the latest thread Codex
// started or resumed.
func lastDeveloper(t *testing.T, log string) string {
	t.Helper()
	var developer string
	for _, l := range codextest.ReadLog(t, log) {
		if l.Method == "thread/start" || l.Method == "thread/resume" {
			var p map[string]any
			must(t, json.Unmarshal(l.Params, &p))
			developer, _ = p["developerInstructions"].(string)
		}
	}
	return developer
}

func projectRoot(t *testing.T, dir string, task int64) string {
	t.Helper()
	var v TaskView
	must(t, call(t, dir, "task.show", idParams{ID: task}, &v))
	return v.ProjectRoot
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
	}
}

func TestAtMostThreeDelegatedTasksRun(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	lead := plannedTask(t, dir, log, "")
	must(t, call(t, dir, "delegate.set", delegateSetParams{Task: lead, On: true}, nil))
	must(t, call(t, dir, "plan.start", taskParams{Task: lead}, nil))
	var entries []string
	for i := range MaxRunningDelegations + 1 {
		entries = append(entries, fmt.Sprintf(`{"title":"part %d","provider":"codex","instructions":"wait here"}`, i))
	}
	must(t, call(t, dir, "turn.start", turnStartParams{Task: lead, Text: "echo:Plan\n```narby-delegate\n[" + strings.Join(entries, ",") + "]\n```"}, nil))
	latestTurn(t, dir, lead)
	var proposed store.Plan
	must(t, call(t, dir, "plan.show", taskParams{Task: lead}, &proposed))
	var approved ApprovedPlan
	must(t, call(t, dir, "plan.approve", planApproveParams{Task: lead, ID: proposed.ID}, &approved))

	states := func() map[string]int {
		var view LeadView
		must(t, call(t, dir, "delegate.list", taskParams{Task: lead}, &view))
		n := map[string]int{}
		for _, c := range view.Children {
			n[c.State]++
		}
		return n
	}
	waitFor(t, func() bool { s := states(); return s["running"] == MaxRunningDelegations && s["waiting"] == 1 })
	time.Sleep(300 * time.Millisecond) // and no more start
	if s := states(); s["running"] != MaxRunningDelegations {
		t.Fatalf("states: %v", s)
	}
	// One stops: the waiting one takes its place.
	must(t, call(t, dir, "turn.stop", taskParams{Task: approved.Delegated[0]}, nil))
	waitFor(t, func() bool {
		s := states()
		return s["interrupted"] == 1 && s["running"] == MaxRunningDelegations && s["waiting"] == 0
	})
}

func TestDelegationsRunningAtStopAreRecovered(t *testing.T) {
	dir := stateDir(t)
	log := filepath.Join(t.TempDir(), "codex.log")
	command := codextest.Command(t, codextest.Options{LogFile: log})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Dir: dir, Version: "test", Codex: command, Ollama: "http://127.0.0.1:1"})
	}()
	status(t, dir, func() error { return nil })

	repo := newRepo(t, "")
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &project))
	var lead TaskView
	must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: "Lead"}, &lead))
	must(t, call(t, dir, "task.start", taskStartParams{ID: lead.ID}, &lead))
	must(t, call(t, dir, "delegate.set", delegateSetParams{Task: lead.ID, On: true}, nil))
	must(t, call(t, dir, "plan.start", taskParams{Task: lead.ID}, nil))
	must(t, call(t, dir, "turn.start", turnStartParams{Task: lead.ID,
		Text: "echo:Plan\n```narby-delegate\n[{\"title\":\"slow\",\"provider\":\"codex\",\"instructions\":\"wait here\"}]\n```"}, nil))
	latestTurn(t, dir, lead.ID)
	var proposed store.Plan
	must(t, call(t, dir, "plan.show", taskParams{Task: lead.ID}, &proposed))
	must(t, call(t, dir, "plan.approve", planApproveParams{Task: lead.ID, ID: proposed.ID}, nil))
	child := func() store.Delegation {
		var view LeadView
		must(t, call(t, dir, "delegate.list", taskParams{Task: lead.ID}, &view))
		return view.Children[0]
	}
	waitFor(t, func() bool { return child().State == "running" })

	cancel()
	<-done
	serveWithCodex(t, dir, command)
	waitFor(t, func() bool { c := child(); return c.State == "lost" && c.Reported })
}
