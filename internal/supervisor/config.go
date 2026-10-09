package supervisor

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/NarForDev/suki/internal/config"
	"github.com/NarForDev/suki/internal/ipc"
	"github.com/NarForDev/suki/internal/store"
)

// RepoConfig is a repository's configuration as clients see it. Local values
// may be secrets, so only their names are included.
type RepoConfig struct {
	Repo        int64    `json:"repo"`
	SharedPath  string   `json:"shared_path"`
	SharedFound bool     `json:"shared_found"`
	LocalPath   string   `json:"local_path"`
	LocalFound  bool     `json:"local_found"`
	Env         []EnvVar `json:"env"`
}

// EnvVar is one variable of the effective environment. Value is empty when
// the local configuration sets it.
type EnvVar struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"`
	Source string `json:"source"` // shared or local
}

func (s *supervisor) configHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"config.show": with(s.showConfig),
	}
}

// localConfigPath is where the machine's own configuration for a repository
// lives: in the state directory, never in the repository.
func (s *supervisor) localConfigPath(repo int64) string {
	return filepath.Join(s.cfg.Dir, "repos", strconv.FormatInt(repo, 10), "config.json")
}

// repoConfig loads a repository's configuration. The shared file is read from
// the registered checkout, not from a task's worktree, where an agent could
// change it.
func (s *supervisor) repoConfig(p store.Project) (config.Config, error) {
	c, err := config.Load(p.Root, s.localConfigPath(p.ID))
	if err != nil {
		return c, ipc.Errorf("bad_config", "%v", err)
	}
	return c, nil
}

func (s *supervisor) showConfig(p repoParams) (any, error) {
	project, err := s.store.Project(p.Repo)
	if err != nil {
		return nil, fmt.Errorf("repo %d: %w", p.Repo, err)
	}
	c, err := s.repoConfig(project)
	if err != nil {
		return nil, err
	}
	view := RepoConfig{
		Repo: project.ID, SharedPath: filepath.Join(project.Root, config.Path), SharedFound: c.SharedFound,
		LocalPath: s.localConfigPath(project.ID), LocalFound: c.LocalFound, Env: []EnvVar{},
	}
	for name, value := range c.Env() {
		if _, local := c.Local.Env[name]; local {
			view.Env = append(view.Env, EnvVar{Name: name, Source: "local"})
		} else {
			view.Env = append(view.Env, EnvVar{Name: name, Value: value, Source: "shared"})
		}
	}
	slices.SortFunc(view.Env, func(a, b EnvVar) int { return strings.Compare(a.Name, b.Name) })
	return view, nil
}
