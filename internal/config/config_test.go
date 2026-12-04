package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadWithoutFilesIsEmpty(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(dir, filepath.Join(dir, "local.json"))
	if err != nil || c.SharedFound || c.LocalFound || len(c.Env()) != 0 {
		t.Fatalf("%+v, %v", c, err)
	}
}

func TestLocalEnvOverridesShared(t *testing.T) {
	root, local := t.TempDir(), filepath.Join(t.TempDir(), "config.json")
	write(t, filepath.Join(root, Path), `{"version": 1, "env": {"NODE_ENV": "development", "API_URL": "http://shared"}}`)
	write(t, local, `{"version": 1, "env": {"API_URL": "http://mine", "TOKEN": "secret"}}`)
	c, err := Load(root, local)
	if err != nil || !c.SharedFound || !c.LocalFound {
		t.Fatalf("%+v, %v", c, err)
	}
	env := c.Env()
	if len(env) != 3 || env["NODE_ENV"] != "development" || env["API_URL"] != "http://mine" || env["TOKEN"] != "secret" {
		t.Fatalf("env: %v", env)
	}
}

func TestLoadRejectsInvalidFiles(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"no version":      {`{"env": {}}`, `missing "version"`},
		"newer version":   {`{"version": 2, "scripts": {}}`, "unsupported version 2"},
		"string version":  {`{"version": "1"}`, "invalid JSON"},
		"unknown field":   {`{"version": 1, "evn": {}}`, `unknown field "evn"`},
		"not JSON":        {`version = 1`, "invalid JSON"},
		"trailing data":   {`{"version": 1} {"version": 1}`, "invalid JSON"},
		"bad env name":    {`{"version": 1, "env": {"A-B": "x"}}`, `invalid variable name "A-B"`},
		"reserved prefix": {`{"version": 1, "env": {"narby_port": "1"}}`, "reserved"},
		"NUL value":       {`{"version": 1, "env": {"A": "a\u0000b"}}`, "NUL"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			shared := filepath.Join(root, Path)
			write(t, shared, tc.content)
			_, err := Load(root, filepath.Join(root, "local.json"))
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), shared) {
				t.Fatalf("want %q naming %s, got %v", tc.want, shared, err)
			}
		})
	}
}

func TestLoadRejectsInvalidLocalFile(t *testing.T) {
	root, local := t.TempDir(), filepath.Join(t.TempDir(), "config.json")
	write(t, local, `{"version": 1, "scripts": {}}`)
	if _, err := Load(root, local); err == nil || !strings.Contains(err.Error(), local) || !strings.Contains(err.Error(), `unknown field "scripts"`) {
		t.Fatalf("got %v", err)
	}
}

func TestLoadRejectsOversizedFile(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, Path), `{"version": 1, "env": {"A": "`+strings.Repeat("x", MaxSize)+`"}}`)
	if _, err := Load(root, filepath.Join(root, "local.json")); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("got %v", err)
	}
}
