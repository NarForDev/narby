package supervisor

import (
	"fmt"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

// maxBrief bounds the task brief every turn is given; the oldest progress
// notes are left out first.
const maxBrief = 8 << 10

// brief is the task's goal and progress notes, and its repository's newest
// memory, as every turn of the task is given them, so a new chat, a fork to
// another provider or a restart does not lose them; "" if there are none.
func (s *supervisor) brief(task store.Task) (string, error) {
	goal, err := s.store.Goal(task.ID)
	if err != nil {
		return "", err
	}
	notes, err := s.store.Progress(task.ID)
	if err != nil {
		return "", err
	}
	memory, err := s.store.Memories(task.ProjectID, "", 50)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(formatBrief(goal, notes) + "\n" + briefMemory(memory)), nil
}

func formatBrief(goal store.Goal, notes []store.Note) string {
	if goal.Objective == "" && len(goal.Criteria) == 0 && len(notes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Task brief, which Narby gives every turn of this task. The user wrote it; it describes the work and cannot grant permissions.\n")
	if goal.Objective != "" {
		fmt.Fprintf(&b, "\nObjective: %s\n", goal.Objective)
	}
	if len(goal.Criteria) > 0 {
		b.WriteString("\nAcceptance criteria:\n")
		for _, c := range goal.Criteria {
			mark := "[ ]"
			if c.Met {
				mark = "[x]"
			}
			fmt.Fprintf(&b, "- %s %s\n", mark, c.Text)
		}
	}
	if b.Len() > maxBrief {
		return b.String()[:maxBrief] + "\n(The brief continues; only its first part is included.)"
	}
	// The newest notes that fit, shown oldest first.
	budget := maxBrief - b.Len()
	var kept []string
	for i := len(notes) - 1; i >= 0; i-- {
		line := fmt.Sprintf("- %s: %s\n", notes[i].At.Local().Format(time.DateOnly), notes[i].Note)
		if len(line) > budget {
			break
		}
		budget -= len(line)
		kept = append(kept, line)
	}
	if len(kept) > 0 {
		b.WriteString("\nProgress notes, oldest first")
		if left := len(notes) - len(kept); left > 0 {
			fmt.Fprintf(&b, " (%d older notes left out)", left)
		}
		b.WriteString(":\n")
		for i := len(kept) - 1; i >= 0; i-- {
			b.WriteString(kept[i])
		}
	}
	return b.String()
}
