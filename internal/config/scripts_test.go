package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScriptsAreValidated(t *testing.T) {
	for name, tc := range map[string]struct{ scripts, want string }{
		"bad name":         {`{"-x": {"command": ["make"]}}`, `invalid name "-x"`},
		"no command":       {`{"build": {"command": []}}`, "scripts.build: command must be"},
		"blank program":    {`{"build": {"command": [" "]}}`, "scripts.build: command must be"},
		"NUL argument":     {`{"build": {"command": ["make", "a\u0000"]}}`, "without NUL"},
		"absolute dir":     {`{"build": {"command": ["make"], "dir": "/etc"}}`, "relative path inside"},
		"escaping dir":     {`{"build": {"command": ["make"], "dir": "../x"}}`, "relative path inside"},
		"bad timeout":      {`{"build": {"command": ["make"], "timeout": "soon"}}`, `timeout "soon"`},
		"long timeout":     {`{"build": {"command": ["make"], "timeout": "3h"}}`, "between 1s and 2h0m0s"},
		"long setup":       {`{"setup": {"command": ["make"], "timeout": "11m"}}`, "between 1s and 10m0s"},
		"unknown property": {`{"build": {"command": ["make"], "shell": true}}`, `unknown field "shell"`},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, Path), `{"version": 1, "scripts": `+tc.scripts+`}`)
			if _, err := Load(root, filepath.Join(root, "local.json")); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestScriptsLoad(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, Path), `{"version": 1, "scripts": {
		"setup": {"command": ["npm", "ci"], "timeout": "5m"},
		"seed": {"command": ["npm", "run", "seed"], "dir": "server/db"}}}`)
	c, err := Load(root, filepath.Join(root, "local.json"))
	if err != nil {
		t.Fatal(err)
	}
	setup, seed := c.Shared.Scripts[Setup], c.Shared.Scripts["seed"]
	if setup.TimeoutDuration() != 5*time.Minute || seed.TimeoutDuration() != DefaultTimeout || seed.Dir != "server/db" || len(seed.Command) != 3 {
		t.Fatalf("%+v %+v", setup, seed)
	}
}

func TestDigestCoversScriptsAndEnv(t *testing.T) {
	base := Shared{Version: 1, Scripts: map[string]Script{"a": {Command: []string{"make"}}}}
	if (Shared{Version: 1, Env: map[string]string{"A": "1"}}).Digest() != "" {
		t.Fatal("digest without scripts")
	}
	digest := base.Digest()
	if len(digest) != 64 || digest != base.Digest() {
		t.Fatalf("digest %q is not stable", digest)
	}
	changed := []Shared{
		{Version: 1, Scripts: map[string]Script{"a": {Command: []string{"make", "all"}}}},
		{Version: 1, Scripts: map[string]Script{"b": {Command: []string{"make"}}}},
		{Version: 1, Scripts: base.Scripts, Env: map[string]string{"PATH": "."}},
	}
	for i, s := range changed {
		if s.Digest() == digest {
			t.Errorf("change %d kept the digest", i)
		}
	}
}
