package supervisor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/config"
)

func TestConfigOverIPC(t *testing.T) {
	dir := stateDir(t)
	startServing(t, dir)
	repo := newRepo(t, "")
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: repo}, &project))
	if err := call(t, dir, "config.show", repoParams{Repo: 99}, nil); errCode(err) != "not_found" {
		t.Fatalf("unknown repo: %v", err)
	}

	var c RepoConfig
	must(t, call(t, dir, "config.show", repoParams{Repo: project.ID}, &c))
	if c.SharedFound || c.LocalFound || len(c.Env) != 0 || !strings.HasPrefix(c.LocalPath, dir) {
		t.Fatalf("empty: %+v", c)
	}

	shared := filepath.Join(project.Root, config.Path)
	must(t, os.MkdirAll(filepath.Dir(shared), 0o700))
	must(t, os.WriteFile(shared, []byte(`{"version": 1, "env": {"MODE": "dev", "API": "http://shared"}}`), 0o600))
	must(t, os.MkdirAll(filepath.Dir(c.LocalPath), 0o700))
	must(t, os.WriteFile(c.LocalPath, []byte(`{"version": 1, "env": {"API": "s3cret-token"}}`), 0o600))
	var raw json.RawMessage
	must(t, call(t, dir, "config.show", repoParams{Repo: project.ID}, &raw))
	must(t, call(t, dir, "config.show", repoParams{Repo: project.ID}, &c))
	want := []EnvVar{{Name: "API", Source: "local"}, {Name: "MODE", Value: "dev", Source: "shared"}}
	if !c.SharedFound || !c.LocalFound || len(c.Env) != 2 || c.Env[0] != want[0] || c.Env[1] != want[1] {
		t.Fatalf("merged: %+v", c)
	}
	if strings.Contains(string(raw), "s3cret") {
		t.Fatalf("local value exposed: %s", raw)
	}

	must(t, os.WriteFile(shared, []byte(`{"version": 7}`), 0o600))
	if err := call(t, dir, "config.show", repoParams{Repo: project.ID}, nil); errCode(err) != "bad_config" || !strings.Contains(err.Error(), "unsupported version 7") {
		t.Fatalf("bad config: %v", err)
	}
}
