package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/github"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/transcript"
)

type mergeParams struct {
	Task         int64  `json:"task"`
	Method       string `json:"method"` // merge, squash or rebase; required unless DryRun
	Auto         bool   `json:"auto"`   // let GitHub merge once its requirements are met
	DeleteBranch bool   `json:"delete_branch"`
	DryRun       bool   `json:"dry_run"`
	// ExpectHead, ExpectNumber and ExpectBase, if set, are the pull request
	// head, number and base the preview showed; the merge is refused if the
	// pull request found now differs.
	ExpectHead   string `json:"expect_head"`
	ExpectNumber int    `json:"expect_number"`
	ExpectBase   string `json:"expect_base"`
}

// MergePlan is what a merge of a task's pull request would do, and whether
// Narby refuses it. GitHub decides the rest: branch protection, required
// reviews and checks, and the user's permissions.
type MergePlan struct {
	Task         int64        `json:"task"`
	Branch       string       `json:"branch"`
	Head         string       `json:"head"` // the task branch's local commit
	Repo         string       `json:"repo"`
	PR           MergePull    `json:"pr"`
	CI           CIStatus     `json:"ci"`
	Todos        []store.Todo `json:"todos"`    // open blocking todos
	Refusals     []string     `json:"refusals"` // why Narby will not ask GitHub to merge
	Notes        []string     `json:"notes"`
	Method       string       `json:"method,omitempty"`
	Auto         bool         `json:"auto"`
	DeleteBranch bool         `json:"delete_branch"`
	Requested    bool         `json:"requested"` // gh accepted the merge (or, with Auto, the auto-merge request)
	Output       string       `json:"output,omitempty"`
}

// MergePull is the pull request a MergePlan merges.
type MergePull struct {
	Number         int    `json:"number"`
	URL            string `json:"url"`
	State          string `json:"state"`
	Draft          bool   `json:"draft"`
	Mergeable      string `json:"mergeable"`
	MergeState     string `json:"merge_state"`
	ReviewDecision string `json:"review_decision"`
	Head           string `json:"head"`
	Base           string `json:"base"`
}

func (s *supervisor) mergeHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"github.merge": with(s.mergeTask),
	}
}

// mergeTask previews, then asks GitHub through gh to merge the pull request
// whose head is the task's branch. Narby itself refuses only for open
// blocking todos, a pull request that is not open or is a draft, or a head
// that moved since the preview; everything else is GitHub's decision, and
// gh's refusal is reported as it gave it. It never passes --admin.
func (s *supervisor) mergeTask(p mergeParams) (any, error) {
	if p.Method != "" && !slices.Contains(github.MergeMethods, p.Method) {
		return nil, badRequest("unknown merge method %q; use merge, squash or rebase", p.Method)
	}
	task, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	repo, err := s.githubReady(task.ProjectRoot)
	if err != nil {
		return nil, err
	}
	head, _, err := git.BranchCommit(s.ops, w.Path, w.Branch)
	if err != nil {
		return nil, err
	}
	plan := MergePlan{Task: task.ID, Branch: w.Branch, Head: head, Repo: repo.String(), Method: p.Method, Auto: p.Auto,
		DeleteBranch: p.DeleteBranch, Refusals: []string{}, Notes: []string{}}
	pr, found, err := s.gh().PullRequestForBranch(s.ops, repo, w.Branch)
	if err != nil {
		return nil, githubError(err)
	}
	if !found || pr.IsCrossRepository {
		return nil, ipc.Errorf("not_found", "%s has no pull request from its own branch %s; push it and open one first", repo, w.Branch)
	}
	m, err := s.gh().MergeState(s.ops, repo, pr.Number)
	if err != nil {
		return nil, githubError(err)
	}
	// gh pr list --head matches a branch name in any fork: act only on the
	// task's own branch in this repository.
	if m.IsCrossRepository || !strings.EqualFold(m.HeadOwner.Login, repo.Owner) || m.HeadRefName != w.Branch {
		return nil, ipc.Errorf("conflict", "pull request #%d's head is %s:%s, not %s in %s; Narby merges only the task's own branch",
			m.Number, transcript.Clean(m.HeadOwner.Login), transcript.Clean(m.HeadRefName), w.Branch, repo)
	}
	plan.PR = MergePull{Number: m.Number, URL: m.URL, State: m.State, Draft: m.IsDraft, Mergeable: m.Mergeable,
		MergeState: m.MergeStateStatus, ReviewDecision: m.ReviewDecision, Head: m.HeadRefOid, Base: m.BaseRefName}
	ci, err := s.taskCI(taskParams{Task: task.ID})
	if err != nil {
		return nil, err
	}
	plan.CI = ci.(CIStatus)
	if plan.Todos, err = s.openBlockers(task.ID); err != nil {
		return nil, err
	}

	if n := len(plan.Todos); n > 0 {
		plan.Refusals = append(plan.Refusals, fmt.Sprintf("%d open blocking todo(s); finish them with `narby todo done %d <id>`", n, task.ID))
	}
	if m.State != "OPEN" {
		plan.Refusals = append(plan.Refusals, fmt.Sprintf("pull request #%d is %s", m.Number, strings.ToLower(m.State)))
	}
	if m.IsDraft {
		plan.Refusals = append(plan.Refusals, fmt.Sprintf("pull request #%d is a draft", m.Number))
	}
	if m.HeadRefOid != "" && m.HeadRefOid != head {
		plan.Notes = append(plan.Notes, fmt.Sprintf("the pull request's head is %s but %s is at %s locally; only what GitHub has is merged",
			short(m.HeadRefOid), w.Branch, short(head)))
	}
	if children, err := s.store.StackChildren(task.ID); err != nil {
		return nil, err
	} else if len(children) > 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("task(s) %s are stacked on this one; once it merges, run `narby stack retarget <task>` for each",
			joinIDs(children)))
	}
	if p.DryRun {
		return plan, nil
	}

	defer s.track()()
	switch {
	case p.Method == "":
		return nil, badRequest("choose how to merge: --merge, --squash or --rebase")
	case len(plan.Refusals) > 0:
		return nil, ipc.Errorf("conflict", "Narby will not merge pull request #%d: %s", m.Number, strings.Join(plan.Refusals, "; "))
	case p.ExpectNumber != 0 && p.ExpectNumber != m.Number:
		return nil, ipc.Errorf("conflict", "%s's pull request is now #%d, not #%d as previewed; run the merge again", w.Branch, m.Number, p.ExpectNumber)
	case p.ExpectBase != "" && p.ExpectBase != m.BaseRefName:
		return nil, ipc.Errorf("conflict", "pull request #%d's base is now %s, not %s as previewed; run the merge again",
			m.Number, transcript.Clean(m.BaseRefName), transcript.Clean(p.ExpectBase))
	case m.HeadRefOid == "": // --match-head-commit needs it
		return nil, ipc.Errorf("github", "GitHub did not report pull request #%d's head commit; run the merge again", m.Number)
	case p.ExpectHead != "" && p.ExpectHead != m.HeadRefOid:
		return nil, ipc.Errorf("conflict", "pull request #%d's head moved to %s since the preview; run the merge again", m.Number, short(m.HeadRefOid))
	}
	out, err := s.gh().Merge(s.ops, repo, m.Number, p.Method, m.HeadRefOid, p.Auto, p.DeleteBranch)
	var ghErr *github.Error
	if errors.As(err, &ghErr) {
		said := cmp(strings.TrimSpace(ghErr.Stderr), fmt.Sprintf("gh exited with status %d", ghErr.ExitCode))
		return nil, ipc.Errorf("github", "GitHub did not merge pull request #%d: %s", m.Number, transcript.Clean(said))
	}
	if err != nil {
		return nil, err
	}
	plan.Requested, plan.Output = true, transcript.Clean(strings.TrimSpace(string(out)))
	return plan, nil
}

func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprint(id)
	}
	return strings.Join(parts, ", ")
}
