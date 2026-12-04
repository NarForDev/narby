package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

const (
	// maxChildren bounds the tasks one plan may delegate; MaxRunningDelegations bounds
	// the delegated tasks running at once, across leads. The rest wait.
	maxChildren           = 6
	MaxRunningDelegations = 3
	// maxResult bounds each child's report in the lead's results message.
	maxResult = 4 << 10
)

// delegateBlock is the fenced block in a plan that lists its delegations.
var delegateBlock = regexp.MustCompile("(?s)```narby-delegate[ \t]*\r?\n(.*?)```")

// delegatePrompt tells a lead's plan-mode turns how to delegate.
var delegatePrompt = fmt.Sprintf(`Delegation: this task may hand parts of its work to other agents, each in a
task and worktree of its own, branched from this task's branch. To do so, end
your plan with a block listing them, which the user approves with the plan:

`+"```"+`narby-delegate
[{"title": "backend", "provider": "codex", "model": "", "instructions": "What this agent should do"}]
`+"```"+`

provider is codex, claude or ollama; model may be "" for the provider's default
(ollama needs one). At most %d entries; instructions at most %d bytes, written
so an agent that has not seen this conversation can do the part alone. Give
each part different files where you can: they run at the same time. Narby runs
them, commits each one's work on its branch and then sends you their reports;
your next turn merges their branches into yours and checks the result. Do the
undelegated parts yourself then. Leave the block out to do all the work yourself.`, maxChildren, maxText)

// delegateSpec is one entry of a plan's delegation block.
type delegateSpec struct {
	Title        string `json:"title"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Instructions string `json:"instructions"`
}

// parseDelegation reads the plan's delegation block; none if it has none.
func parseDelegation(plan string) ([]delegateSpec, error) {
	m := delegateBlock.FindStringSubmatch(plan)
	if m == nil {
		return nil, nil
	}
	var specs []delegateSpec
	dec := json.NewDecoder(strings.NewReader(m[1]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&specs); err != nil {
		return nil, fmt.Errorf("its narby-delegate block is not a JSON list of delegations: %v", err)
	}
	if len(specs) == 0 || len(specs) > maxChildren {
		return nil, fmt.Errorf("its narby-delegate block must list 1 to %d delegations", maxChildren)
	}
	for i, d := range specs {
		d.Title, d.Instructions = strings.TrimSpace(d.Title), strings.TrimSpace(d.Instructions)
		switch {
		case d.Title == "" || utf8.RuneCountInString(d.Title) > 100:
			return nil, fmt.Errorf("delegation %d needs a title of 1 to 100 characters", i+1)
		case d.Instructions == "" || len(d.Instructions) > maxText:
			return nil, fmt.Errorf("delegation %d (%s) needs instructions of 1 to %d bytes", i+1, d.Title, maxText)
		case d.Provider != "codex" && d.Provider != "claude" && d.Provider != "ollama":
			return nil, fmt.Errorf("delegation %d (%s) names provider %q; use codex, claude or ollama", i+1, d.Title, d.Provider)
		}
		if err := agent.CheckNames(agent.Settings{Model: d.Model}); err != nil {
			return nil, fmt.Errorf("delegation %d (%s): %v", i+1, d.Title, err)
		}
		specs[i] = d
	}
	return specs, nil
}

type delegateSetParams struct {
	Task int64 `json:"task"`
	On   bool  `json:"on"`
}

// LeadView is a lead task and the tasks it delegated.
type LeadView struct {
	Task     int64              `json:"task"`
	Lead     bool               `json:"lead"`
	Children []store.Delegation `json:"children"`
}

func (s *supervisor) delegateHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"delegate.set":  with(s.setLead),
		"delegate.list": with(func(p taskParams) (any, error) { return s.leadView(p.Task) }),
	}
}

func (s *supervisor) setLead(p delegateSetParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	if _, err := s.store.Delegation(p.Task); err == nil && p.On {
		return nil, ipc.Errorf("conflict", "task %d was delegated by another task; delegated tasks cannot delegate further", p.Task)
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err := s.store.SetLead(p.Task, p.On); err != nil {
		return nil, err
	}
	return s.leadView(p.Task)
}

func (s *supervisor) leadView(taskID int64) (LeadView, error) {
	if _, err := s.store.Task(taskID); err != nil {
		return LeadView{}, fmt.Errorf("task %d: %w", taskID, err)
	}
	lead, err := s.store.IsLead(taskID)
	if err != nil {
		return LeadView{}, err
	}
	children, err := s.store.Delegations(taskID)
	return LeadView{Task: taskID, Lead: lead, Children: children}, err
}

// leadPrompt is what a lead's plan-mode turn adds to its brief; "" for
// other tasks.
func (s *supervisor) leadPrompt(taskID int64) (string, error) {
	lead, err := s.store.IsLead(taskID)
	if err != nil || !lead {
		return "", err
	}
	return delegatePrompt, nil
}

// delegationsPending reports whether some of the lead's plan planID's
// delegations have not been reported to it yet.
func (s *supervisor) delegationsPending(lead int64, planID string) (bool, error) {
	children, err := s.store.Delegations(lead)
	for _, c := range children {
		if c.PlanID == planID && !c.Reported {
			return true, err
		}
	}
	return false, err
}

// delegate creates the child tasks the approved plan lists, stacked on the
// lead so their branches start from its branch, and starts as many as may
// run. It returns their ids.
func (s *supervisor) delegate(lead store.Task, plan store.Plan, specs []delegateSpec) ([]int64, error) {
	branch, ok, err := s.taskBranch(lead.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ipc.Errorf("conflict", "task %d has no branch to delegate from; start it first", lead.ID)
	}
	var ids []int64
	for _, d := range specs {
		created, err := s.createTask(taskCreateParams{Project: lead.ProjectID, Title: d.Title, Objective: d.Instructions,
			Provider: d.Provider, Settings: agent.Settings{Model: d.Model}})
		if err != nil {
			return ids, fmt.Errorf("create the delegated task %q: %w", d.Title, err)
		}
		child := created.(TaskView).ID
		ids = append(ids, child)
		if err := s.store.SetStackParent(child, lead.ID); err != nil {
			return ids, err
		}
		if err := s.store.AddDelegation(child, lead.ID, plan.ID, childPrompt(lead, branch, d, specs)); err != nil {
			return ids, err
		}
	}
	go s.runDelegations()
	return ids, nil
}

// childPrompt is a delegated task's first message: its part, and enough of
// the lead's work for an agent that has not seen the lead's conversation.
func childPrompt(lead store.Task, branch string, d delegateSpec, all []delegateSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are one of several agents working on parts of task %d, %q, at the same time. "+
		"Your worktree is your own; its branch started from the lead's branch %s.\n\nYour part (%s):\n%s\n",
		lead.ID, lead.Title, branch, d.Title, d.Instructions)
	if len(all) > 1 {
		b.WriteString("\nThe other parts, which other agents are doing now; leave their work to them:\n")
		for _, o := range all {
			if o.Title != d.Title {
				fmt.Fprintf(&b, "- %s (%s)\n", o.Title, o.Provider)
			}
		}
	}
	b.WriteString("\nDo only your part, then end with a short report: what you changed, which files, and anything " +
		"unfinished or uncertain. Narby commits your changes to your branch when you finish; the lead merges them.")
	return b.String()
}

// runDelegations starts waiting delegated tasks, oldest first, while fewer
// than MaxRunningDelegations run. A task that cannot start ends with state "error".
func (s *supervisor) runDelegations() {
	defer s.track()()
	s.delegateMu.Lock()
	defer s.delegateMu.Unlock()
	for s.ops.Err() == nil {
		running, err := s.store.DelegationsIn("running")
		if err != nil {
			log.Printf("delegations: %v", err)
			return
		}
		waiting, err := s.store.DelegationsIn("waiting")
		if err != nil || len(waiting) == 0 || len(running) >= MaxRunningDelegations {
			if err != nil {
				log.Printf("delegations: %v", err)
			}
			return
		}
		d := waiting[0]
		if err := s.startChild(d); err != nil {
			if setErr := s.store.SetDelegation(d.TaskID, "error", err.Error()); setErr != nil {
				log.Printf("task %d: record that it could not start: %v", d.TaskID, setErr)
				return
			}
			s.reportDelegations(d.LeadID, d.PlanID)
		}
	}
}

func (s *supervisor) startChild(d store.Delegation) error {
	if _, err := s.startTask(taskStartParams{ID: d.TaskID}); err != nil {
		return err
	}
	// Running first: the turn can end before beginTurn returns.
	if err := s.store.SetDelegation(d.TaskID, "running", ""); err != nil {
		return err
	}
	_, err := s.beginTurn(d.TaskID, d.Prompt)
	return err
}

// delegatedTurnEnded records how a delegated task's turn ended, commits its
// work if it completed, starts waiting tasks, and reports to the lead once
// all its plan's tasks have ended.
func (s *supervisor) delegatedTurnEnded(taskID, turnID int64, state string) {
	defer s.track()()
	if s.ops.Err() != nil { // stopping: turns end because of it; the next start recovers them
		return
	}
	d, err := s.store.Delegation(taskID)
	if err != nil || d.State != "running" {
		return
	}
	result, err := s.store.TurnMessage(turnID)
	if err != nil {
		log.Printf("task %d: read its report: %v", taskID, err)
	}
	if state == "completed" {
		result = s.commitChild(d) + result
	}
	if err := s.store.SetDelegation(taskID, state, result); err != nil {
		log.Printf("task %d: record how it ended: %v", taskID, err)
		return
	}
	s.runDelegations()
	s.reportDelegations(d.LeadID, d.PlanID)
}

// commitChild commits everything in the delegated task's worktree and says
// where its work is, as the first line of its report.
func (s *supervisor) commitChild(d store.Delegation) string {
	branch, _, _ := s.taskBranch(d.TaskID)
	r, err := s.commitTask(commitParams{Task: d.TaskID, Message: fmt.Sprintf("%s (delegated by task %d)", d.Title, d.LeadID), All: true})
	var e *ipc.Error
	switch {
	case err == nil:
		return fmt.Sprintf("Committed as %s on branch %s.\n\n", shortCommit(r.(CommitResult).Commit), branch)
	case errors.As(err, &e) && e.Code == "conflict" && strings.HasPrefix(e.Message, "nothing to commit"):
		return fmt.Sprintf("No changes left uncommitted; its work, if any, is on branch %s.\n\n", branch)
	default:
		return fmt.Sprintf("Narby could not commit its work (%v); it is uncommitted in its worktree, on branch %s.\n\n", err, branch)
	}
}

func shortCommit(c string) string { return c[:min(len(c), 12)] }

// reportDelegations sends the lead the reports of its plan planID's
// delegated tasks, once, after all have ended: as its next message, queued
// if a turn is running.
func (s *supervisor) reportDelegations(lead int64, planID string) {
	ok, err := s.store.MarkReported(lead, planID)
	if err != nil || !ok {
		if err != nil {
			log.Printf("task %d: record its delegations reported: %v", lead, err)
		}
		return
	}
	children, err := s.store.Delegations(lead)
	if err != nil {
		log.Printf("task %d: read its delegations: %v", lead, err)
		return
	}
	var b strings.Builder
	b.WriteString("Your delegated tasks have ended. Below are their reports, written by their agents. " +
		"Merge each completed task's branch into yours (for example `git merge <branch>`), resolve any conflicts, " +
		"finish what the plan leaves to you, and check the result against the plan.\n")
	for _, c := range children {
		if c.PlanID != planID {
			continue
		}
		report := c.Result
		if len(report) > maxResult {
			report = report[:maxResult] + "\n(report cut)"
		}
		fmt.Fprintf(&b, "\n## Task %d: %s (%s)\n\n%s\n", c.TaskID, c.Title, c.State, strings.TrimSpace(report))
	}
	text := b.String()
	if len(text) > maxPrompt {
		text = text[:maxPrompt-20] + "\n(reports cut)"
	}
	if _, err := s.startTurn(turnStartParams{Task: lead, Text: text, Queue: true}); err != nil {
		log.Printf("task %d: give it its delegated tasks' reports: %v", lead, err)
	}
}

// recoverDelegations ends the delegated tasks that were running when the
// supervisor last stopped, whose turns are gone, reports to their leads, and
// starts waiting ones.
func (s *supervisor) recoverDelegations() {
	running, err := s.store.DelegationsIn("running")
	if err != nil {
		log.Printf("delegations: %v", err)
		return
	}
	for _, d := range running {
		if s.agents.Running(d.TaskID) {
			continue
		}
		if err := s.store.SetDelegation(d.TaskID, "lost", "The supervisor stopped while it ran; its worktree keeps what it did."); err != nil {
			log.Printf("task %d: %v", d.TaskID, err)
			continue
		}
		s.reportDelegations(d.LeadID, d.PlanID)
	}
	s.runDelegations()
}
