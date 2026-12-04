package supervisor

import (
	"encoding/json"
	"os"

	"github.com/NarForDev/narby/internal/proc"
	"github.com/NarForDev/narby/internal/store"
)

// Diagnostics is the "diagnostics" response: what `narby doctor` reports
// about a running supervisor.
type Diagnostics struct {
	Supervisor    Status              `json:"supervisor"`
	SchemaVersion int                 `json:"schema_version"`
	SchemaLatest  int                 `json:"schema_latest"` // the newest this build knows
	RunningTurns  []store.RunningTurn `json:"running_turns"`
	// Processes is the supervisor and its descendants (agents, checks, git),
	// supervisor first. ProcessError says why it is missing.
	Processes    []proc.Info `json:"processes"`
	ProcessError string      `json:"process_error,omitempty"`
}

func (s *supervisor) diagnosticsHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"diagnostics": func(json.RawMessage) (any, error) { return s.diagnostics() },
	}
}

func (s *supervisor) diagnostics() (Diagnostics, error) {
	st, err := s.status()
	if err != nil {
		return Diagnostics{}, err
	}
	d := Diagnostics{Supervisor: st}
	if d.SchemaVersion, d.SchemaLatest, err = s.store.Schema(); err != nil {
		return Diagnostics{}, err
	}
	if d.RunningTurns, err = s.store.RunningTurns(); err != nil {
		return Diagnostics{}, err
	}
	// Process details are best effort: the rest is still worth reporting.
	if d.Processes, err = proc.Inspect(os.Getpid()); err != nil {
		d.ProcessError = err.Error()
	}
	return d, nil
}
