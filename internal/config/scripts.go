package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Lifecycle script names. Setup runs after a task's worktree is created and
// cleanup before it is removed; any other script runs on demand.
const (
	Setup   = "setup"
	Cleanup = "cleanup"
)

const (
	DefaultTimeout   = 10 * time.Minute
	MaxTimeout       = 2 * time.Hour
	MaxLifecycleTime = 10 * time.Minute // setup and cleanup hold up start and remove
	maxArgs          = 100
	maxArg           = 4096
)

// Script is a named project command. It runs without a shell, in Dir within
// a task's worktree, with the configured environment.
type Script struct {
	Command []string `json:"command"`
	Dir     string   `json:"dir,omitempty"`     // relative to the worktree
	Timeout string   `json:"timeout,omitempty"` // a Go duration such as "5m"
}

// TimeoutDuration is the script's timeout; check has validated it.
func (s Script) TimeoutDuration() time.Duration {
	d, err := time.ParseDuration(s.Timeout)
	if err != nil || s.Timeout == "" {
		return DefaultTimeout
	}
	return d
}

var scriptName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

func checkScripts(scripts map[string]Script) error {
	for name, s := range scripts {
		if !scriptName.MatchString(name) {
			return fmt.Errorf("scripts: invalid name %q: use 1 to 40 letters, digits, '.', '_' or '-'", name)
		}
		if err := s.check(name); err != nil {
			return fmt.Errorf("scripts.%s: %w", name, err)
		}
	}
	return nil
}

func (s Script) check(name string) error {
	if len(s.Command) == 0 || len(s.Command) > maxArgs || strings.TrimSpace(s.Command[0]) == "" {
		return fmt.Errorf("command must be a program and up to %d arguments", maxArgs-1)
	}
	for _, arg := range s.Command {
		if len(arg) > maxArg || strings.ContainsRune(arg, 0) {
			return fmt.Errorf("each argument must be at most %d bytes, without NUL", maxArg)
		}
	}
	if s.Dir != "" && !filepath.IsLocal(s.Dir) {
		return fmt.Errorf("dir %q must be a relative path inside the worktree", s.Dir)
	}
	limit := MaxTimeout
	if name == Setup || name == Cleanup {
		limit = MaxLifecycleTime
	}
	if s.Timeout != "" {
		d, err := time.ParseDuration(s.Timeout)
		if err != nil || d < time.Second || d > limit {
			return fmt.Errorf("timeout %q must be a duration between 1s and %s", s.Timeout, limit)
		}
	}
	return nil
}

// Digest identifies the scripts, the shared environment and the files to
// copy exactly, so that trusting them is tied to what was reviewed: env can
// change what a script runs (PATH, for one), and a copied file is put where
// the agent reads it. It is empty when there are no scripts and no files to
// copy. Without copy, it is what it was before copy existed.
func (s Shared) Digest() string {
	if len(s.Scripts) == 0 && len(s.Copy) == 0 {
		return ""
	}
	data, err := json.Marshal(struct {
		Env     map[string]string `json:"env"`
		Scripts map[string]Script `json:"scripts"`
		Copy    []string          `json:"copy,omitempty"`
	}{s.Env, s.Scripts, s.Copy}) // map keys are sorted
	if err != nil {
		panic(err) // strings and slices of strings always marshal
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
