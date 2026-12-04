package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

// planApproveParams name the plan approved by the id `plan show` gave, so
// a plan proposed after the user read it is not approved by mistake.
type planApproveParams struct {
	Task int64  `json:"task"`
	ID   string `json:"id"`
}

func (s *supervisor) planHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"plan.start":   with(s.startPlan),
		"plan.show":    with(s.showPlan),
		"plan.approve": with(s.approvePlan),
		"plan.cancel":  with(s.cancelPlan),
	}
}

// startPlan puts the task in plan mode: its turns run read-only and
// propose a plan, until the user approves one or cancels.
func (s *supervisor) startPlan(p taskParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	provider, _, err := s.agents.Settings(p.Task)
	if err != nil {
		return nil, err
	}
	if !agent.TakesTurnOptions(provider) {
		return nil, badRequest("%s cannot run in plan mode", provider.Name())
	}
	return s.store.StartPlan(p.Task, time.Now())
}

func (s *supervisor) showPlan(p taskParams) (any, error) {
	plan, err := s.store.Plan(p.Task)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ipc.Errorf("not_found", "task %d has no plan; start plan mode with `narby plan start %d`", p.Task, p.Task)
	}
	return plan, err
}

// approvePlan approves the plan the task's latest plan-mode turn proposed.
// Plan mode ends, and the task's next turn is given the plan to carry out.
func (s *supervisor) approvePlan(p planApproveParams) (any, error) {
	if p.ID == "" {
		return nil, badRequest("name the plan to approve by the id `narby plan show %d` shows", p.Task)
	}
	if s.agents.Running(p.Task) {
		return nil, ipc.Errorf("conflict", "task %d has a running turn; approve its plan once it completes", p.Task)
	}
	task, err := s.store.Task(p.Task)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	// A lead's plan may delegate: its block is checked before approving.
	var specs []delegateSpec
	if lead, err := s.store.IsLead(p.Task); err != nil {
		return nil, err
	} else if proposed, err := s.store.Plan(p.Task); lead && err == nil && proposed.ID == p.ID {
		if specs, err = parseDelegation(proposed.Text); err != nil {
			return nil, ipc.Errorf("conflict", "task %d's plan cannot be approved: %v; ask its agent to correct the plan", p.Task, err)
		}
	}
	plan, err := s.store.ApprovePlan(p.Task, p.ID, time.Now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, ipc.Errorf("not_found", "task %d has no plan; start plan mode with `narby plan start %d`", p.Task, p.Task)
	case errors.Is(err, store.ErrConflict) && plan.State == "planning" && plan.Text == "":
		return nil, ipc.Errorf("conflict", "task %d has no proposed plan yet: ask for one with `narby chat %d`", p.Task, p.Task)
	case errors.Is(err, store.ErrConflict) && plan.State == "planning":
		return nil, ipc.Errorf("conflict", "task %d's proposed plan is now %s, not %s; read it with `narby plan show %d` before approving",
			p.Task, plan.ID, p.ID, p.Task)
	case errors.Is(err, store.ErrConflict):
		return nil, ipc.Errorf("conflict", "task %d's plan is %s, not waiting for approval", p.Task, plan.State)
	case err != nil || len(specs) == 0:
		return ApprovedPlan{Plan: plan}, err
	}
	delegated, err := s.delegate(task, plan, specs)
	return ApprovedPlan{Plan: plan, Delegated: delegated}, err
}

// ApprovedPlan is an approved plan and the tasks it delegated.
type ApprovedPlan struct {
	store.Plan
	Delegated []int64 `json:"delegated,omitempty"`
}

// cancelPlan ends plan mode and forgets the plan.
func (s *supervisor) cancelPlan(p taskParams) (any, error) {
	plan, err := s.store.Plan(p.Task)
	if err == nil {
		err = s.store.RemovePlan(p.Task)
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, ipc.Errorf("not_found", "task %d has no plan", p.Task)
	}
	return plan, err
}

// startAgentTurn starts a turn with what the task's plan and personality
// profile add to it: a plan-mode turn is read-only, the turn after a plan
// was approved is given the plan, and a profile's instructions go to the
// provider's instruction channel. They apply to whichever of the task's
// chats runs the turn: chatID, or its current chat if 0.
func (s *supervisor) startAgentTurn(taskID, chatID int64, cwd, base, text string) (agent.Started, error) {
	opts := agent.TurnOptions{Base: base}
	provider, settings, err := s.agents.ChatSettings(taskID, chatID)
	if err != nil {
		return agent.Started{}, err
	}
	task, err := s.store.Task(taskID)
	if err != nil {
		return agent.Started{}, err
	}
	if opts.Brief, err = s.brief(task); err != nil {
		return agent.Started{}, err
	}
	opts.Memory = taskMemory{s: s, project: task.ProjectID, task: taskID, provider: provider.Name()}
	if settings.Personality != "" {
		profile, err := s.store.Personality(settings.Personality)
		switch {
		case err == nil:
			opts.Personality = profile.Instructions
		case errors.Is(err, store.ErrNotFound) && agent.TakesTurnOptions(provider):
			return agent.Started{}, missingProfile(settings.Personality)
		case !errors.Is(err, store.ErrNotFound):
			return agent.Started{}, err
		} // not a profile: left to the provider to offer or refuse
	}
	plan, err := s.store.Plan(taskID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return agent.Started{}, err
	}
	prompt := text
	given := false // the approved plan is given to this turn
	switch plan.State {
	case "planning":
		opts.Plan = true
		lead, err := s.leadPrompt(taskID)
		if err != nil {
			return agent.Started{}, err
		}
		opts.Brief = strings.TrimSpace(opts.Brief + "\n\n" + lead)
	case "approved":
		// A lead whose delegated tasks are still working is given the plan
		// with their reports.
		pending, err := s.delegationsPending(taskID, plan.ID)
		if err != nil {
			return agent.Started{}, err
		}
		if !pending {
			prompt, given = "The user approved this plan. Carry it out now.\n\n"+plan.Text+"\n\n---\n\n"+text, true
		}
	}
	if (opts.Plan || opts.Personality != "") && !agent.TakesTurnOptions(provider) {
		return agent.Started{}, ipc.Errorf("conflict", "%s cannot run plan mode or personality profiles", provider.Name())
	}
	// Held across the start, so the turn is recorded before planGiven can
	// see it end.
	s.planMu.Lock()
	defer s.planMu.Unlock()
	started, err := s.agents.StartChatWith(taskID, chatID, cwd, prompt, opts)
	if err == nil && given {
		s.planTurns[taskID] = started.TurnID
	}
	return started, err
}

// planGiven records that the task's approved plan was carried out once the
// turn given it completes. A turn that fails, is stopped or is lost leaves
// the plan approved, so the next turn is given it again.
func (s *supervisor) planGiven(taskID, turnID int64, state string) {
	s.planMu.Lock()
	given, ok := s.planTurns[taskID]
	if ok && given == turnID {
		delete(s.planTurns, taskID)
	}
	s.planMu.Unlock()
	if !ok || given != turnID || state != "completed" {
		return
	}
	if err := s.store.FinishPlan(taskID); err != nil {
		log.Printf("task %d: record the plan given: %v", taskID, err)
	}
}
