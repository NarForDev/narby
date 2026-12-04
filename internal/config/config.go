// Package config reads a repository's shared Narby configuration,
// .narby/config.json, and the machine-local settings that go with it.
//
// The shared file is committed with the repository. Machine-specific and
// secret values, such as tokens in environment variables, belong in the local
// file in Narby's state directory, which is never in the repository.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Version is the only configuration version this build reads.
const Version = 1

// MaxSize bounds a configuration file.
const MaxSize = 1 << 20

// Path is where the shared configuration lives in a repository.
var Path = filepath.Join(".narby", "config.json")

// Shared is .narby/config.json.
type Shared struct {
	Version int `json:"version"`
	// Env is for the commands Narby runs for the repository. Values are
	// visible to everyone with the repository: no secrets.
	Env map[string]string `json:"env,omitempty"`
	// Scripts are named project commands; see Setup and Cleanup.
	Scripts map[string]Script `json:"scripts,omitempty"`
	// Copy lists files to copy from the repository's checkout into each new
	// worktree, such as .env files git ignores; see CheckCopy.
	Copy []string `json:"copy,omitempty"`
}

// Local is the machine's own configuration for one repository.
type Local struct {
	Version int `json:"version"`
	// Env adds to and overrides the shared Env. Secrets go here.
	Env map[string]string `json:"env,omitempty"`
}

// Config is a repository's configuration: the shared file and the local one.
type Config struct {
	Shared Shared
	Local  Local
	// SharedFound and LocalFound report which files exist. A missing file is
	// an empty configuration.
	SharedFound, LocalFound bool
}

// Env is the shared environment with the local one applied over it.
func (c Config) Env() map[string]string {
	env := make(map[string]string, len(c.Shared.Env)+len(c.Local.Env))
	for k, v := range c.Shared.Env {
		env[k] = v
	}
	for k, v := range c.Local.Env {
		env[k] = v
	}
	return env
}

// Load reads the shared configuration in the repository at root and the
// local configuration at localPath. Errors name the offending file.
func Load(root, localPath string) (Config, error) {
	var c Config
	var err error
	if c.SharedFound, err = read(filepath.Join(root, Path), &c.Shared); err != nil {
		return c, err
	}
	if err = checkEnv(c.Shared.Env); err == nil {
		err = checkScripts(c.Shared.Scripts)
	}
	if err == nil {
		err = checkCopy(c.Shared.Copy)
	}
	if err != nil {
		return c, fmt.Errorf("%s: %w", filepath.Join(root, Path), err)
	}
	if c.LocalFound, err = read(localPath, &c.Local); err != nil {
		return c, err
	}
	if err := checkEnv(c.Local.Env); err != nil {
		return c, fmt.Errorf("%s: %w", localPath, err)
	}
	return c, nil
}

// read decodes the file at path into v, a pointer to a struct with a Version
// field. It reports false, and leaves v empty, if there is no file.
func read(path string, v any) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return true, fmt.Errorf("%s: %w", path, err)
	}
	if len(data) > MaxSize {
		return true, fmt.Errorf("%s: larger than %d bytes", path, MaxSize)
	}
	if err := decode(data, v); err != nil {
		return true, fmt.Errorf("%s: %w", path, err)
	}
	return true, nil
}

// decode checks the version before anything else, so that a file from a
// newer Narby is reported as such rather than as a list of unknown fields.
func decode(data []byte, v any) error {
	var header struct {
		Version *int `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	switch {
	case header.Version == nil:
		return fmt.Errorf(`missing "version"; add "version": %d`, Version)
	case *header.Version != Version:
		return fmt.Errorf("unsupported version %d; this narby reads version %d", *header.Version, Version)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(v) // json.Unmarshal above rejected trailing data
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// checkEnv rejects names a process environment cannot hold and the NARBY_
// prefix, which Narby sets itself.
func checkEnv(env map[string]string) error {
	for name, value := range env {
		switch {
		case !envName.MatchString(name):
			return fmt.Errorf("env: invalid variable name %q", name)
		case strings.HasPrefix(strings.ToUpper(name), "NARBY_"):
			return fmt.Errorf("env: %s: the NARBY_ prefix is reserved", name)
		case strings.ContainsRune(value, 0):
			return fmt.Errorf("env: %s: value contains NUL", name)
		}
	}
	return nil
}
