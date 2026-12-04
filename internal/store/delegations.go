package store

import (
	"database/sql"
	"errors"
)

// Delegation is a child task that a lead task's approved plan started.
type Delegation struct {
	TaskID   int64  `json:"task_id"`
	Title    string `json:"title"`
	LeadID   int64  `json:"lead_id"`
	PlanID   string `json:"plan_id"`
	Prompt   string `json:"-"`
	State    string `json:"state"`
	Result   string `json:"result,omitempty"`
	Reported bool   `json:"reported"`
}

// SetLead allows or stops the task's approved plans delegating work.
func (s *Store) SetLead(taskID int64, on bool) error {
	var err error
	if on {
		_, err = s.db.Exec(`INSERT INTO task_leads (task_id) VALUES (?) ON CONFLICT DO NOTHING`, taskID)
	} else {
		_, err = s.db.Exec(`DELETE FROM task_leads WHERE task_id = ?`, taskID)
	}
	return err
}

// IsLead reports whether the task's approved plans may delegate.
func (s *Store) IsLead(taskID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM task_leads WHERE task_id = ?`, taskID).Scan(&n)
	return n > 0, err
}

// AddDelegation records child as delegated by lead's plan, waiting to run.
func (s *Store) AddDelegation(child, lead int64, planID, prompt string) error {
	_, err := s.db.Exec(`INSERT INTO delegations (task_id, lead_id, plan_id, prompt, state) VALUES (?, ?, ?, ?, 'waiting')`,
		child, lead, planID, prompt)
	return err
}

const delegationColumns = `d.task_id, t.title, d.lead_id, d.plan_id, d.prompt, d.state, d.result, d.reported
	FROM delegations d JOIN tasks t ON t.id = d.task_id`

func (s *Store) delegations(where string, args ...any) ([]Delegation, error) {
	rows, err := s.db.Query(`SELECT `+delegationColumns+` WHERE `+where+` ORDER BY d.task_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delegation{}
	for rows.Next() {
		var d Delegation
		if err := rows.Scan(&d.TaskID, &d.Title, &d.LeadID, &d.PlanID, &d.Prompt, &d.State, &d.Result, &d.Reported); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Delegation returns the delegation of child task taskID; ErrNotFound if it
// was not delegated.
func (s *Store) Delegation(taskID int64) (Delegation, error) {
	list, err := s.delegations(`d.task_id = ?`, taskID)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Delegation{}, err
	}
	return list[0], nil
}

// Delegations returns the children lead delegated, oldest first.
func (s *Store) Delegations(lead int64) ([]Delegation, error) {
	return s.delegations(`d.lead_id = ?`, lead)
}

// DelegationsIn returns the delegations in state, oldest first.
func (s *Store) DelegationsIn(state string) ([]Delegation, error) {
	return s.delegations(`d.state = ?`, state)
}

// SetDelegation records the child's state and result.
func (s *Store) SetDelegation(taskID int64, state, result string) error {
	_, err := s.db.Exec(`UPDATE delegations SET state = ?, result = ? WHERE task_id = ?`, state, result, taskID)
	return err
}

// MarkReported records that the results of lead's plan planID were given to
// the lead. It reports false if they already were, or a child is still
// waiting or running.
func (s *Store) MarkReported(lead int64, planID string) (bool, error) {
	result, err := s.db.Exec(`UPDATE delegations SET reported = 1 WHERE lead_id = ? AND plan_id = ? AND reported = 0
		AND NOT EXISTS (SELECT 1 FROM delegations WHERE lead_id = ? AND plan_id = ? AND state IN ('waiting', 'running'))`,
		lead, planID, lead, planID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// TurnMessage is the last message the turn's agent wrote; "" if none.
func (s *Store) TurnMessage(turnID int64) (string, error) {
	var text string
	err := s.db.QueryRow(`SELECT coalesce(json_extract(data, '$.text'), '') FROM events
		WHERE turn_id = ? AND type = 'message' ORDER BY seq DESC LIMIT 1`, turnID).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return text, err
}
