package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/NarForDev/suki/internal/agent"
	"github.com/NarForDev/suki/internal/ipc"
	"github.com/NarForDev/suki/internal/store"
)

// PresetFileVersion is the only preset file version this build reads.
const PresetFileVersion = 1

// MaxPresetFile bounds a preset file to import. Even with every byte
// escaped, it fits in one IPC frame; real files are a few KB.
const MaxPresetFile = 64 << 10

// PresetFile is what `suki preset export` writes and `import` reads. Presets
// hold no credentials.
type PresetFile struct {
	Version int            `json:"version"`
	Presets []store.Preset `json:"presets"`
}

type presetParams struct {
	store.Preset
	Task    int64    `json:"task"`    // preset.apply
	Names   []string `json:"names"`   // preset.export: all if empty
	Data    string   `json:"data"`    // preset.import: the file's contents
	Replace bool     `json:"replace"` // preset.import
}

func (s *supervisor) presetHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"preset.add":    with(s.addPreset),
		"preset.list":   func(json.RawMessage) (any, error) { return s.store.Presets() },
		"preset.show":   with(func(p presetParams) (any, error) { return s.preset(p.Name) }),
		"preset.remove": with(s.removePreset),
		"preset.apply":  with(s.applyPreset),
		"preset.export": with(s.exportPresets),
		"preset.import": with(s.importPresets),
	}
}

func (s *supervisor) preset(name string) (store.Preset, error) {
	p, err := s.store.Preset(name)
	if err != nil {
		return p, fmt.Errorf("preset %s: %w", name, err)
	}
	return p, nil
}

// checkPreset validates a preset against the providers this suki runs.
func (s *supervisor) checkPreset(p store.Preset) error {
	if !snippetName.MatchString(p.Name) {
		return badRequest("invalid preset name %q: use 1 to 40 letters, digits, '.', '_' or '-', starting with a letter or digit", p.Name)
	}
	if utf8.RuneCountInString(p.Description) > 200 || strings.ContainsFunc(p.Description, unicode.IsControl) {
		return badRequest("preset %s: the description must be one line of at most 200 characters", p.Name)
	}
	var provider agent.Provider
	var names []string
	for _, a := range providers(s.cfg) {
		names = append(names, a.Name())
		if a.Name() == p.Provider {
			provider = a
		}
	}
	if provider == nil {
		return badRequest("preset %s: unknown provider %q; choose from: %s", p.Name, p.Provider, choices(names))
	}
	ctx, cancel := context.WithTimeout(s.ops, 30*time.Second)
	defer cancel()
	if err := checkSettings(ctx, provider, p.Settings); err != nil {
		var ipcErr *ipc.Error
		if errors.As(err, &ipcErr) {
			return badRequest("preset %s: %s", p.Name, ipcErr.Message)
		}
		return err
	}
	return nil
}

func (s *supervisor) addPreset(p presetParams) (any, error) {
	if err := s.checkPreset(p.Preset); err != nil {
		return nil, err
	}
	if err := s.store.AddPreset(p.Preset); errors.Is(err, store.ErrConflict) {
		return nil, ipc.Errorf("conflict", "a preset named %s already exists; remove it first with `suki preset rm %s`", p.Name, p.Name)
	} else if err != nil {
		return nil, err
	}
	return p.Preset, nil
}

func (s *supervisor) removePreset(p presetParams) (any, error) {
	preset, err := s.preset(p.Name)
	if err == nil {
		err = s.store.RemovePreset(p.Name)
	}
	if err != nil {
		return nil, err
	}
	return preset, nil
}

// applyPreset sets the task's settings for its next turns. A task keeps its
// agent, so the preset must be for the task's provider.
func (s *supervisor) applyPreset(p presetParams) (any, error) {
	preset, err := s.preset(p.Name)
	if err != nil {
		return nil, err
	}
	provider, _, err := s.agents.Settings(p.Task)
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	if provider.Name() != preset.Provider {
		return nil, badRequest("preset %s is for %s, but task %d works with %s; a task keeps its agent", preset.Name, preset.Provider, p.Task, provider.Name())
	}
	if err := s.checkPreset(preset); err != nil {
		return nil, err
	}
	if err := s.agents.SetSettings(p.Task, preset.Settings); err != nil {
		return nil, err
	}
	return preset, nil
}

func (s *supervisor) exportPresets(p presetParams) (any, error) {
	file := PresetFile{Version: PresetFileVersion, Presets: []store.Preset{}}
	if len(p.Names) == 0 {
		all, err := s.store.Presets()
		file.Presets = all
		return file, err
	}
	for i, name := range p.Names {
		if slices.Contains(p.Names[:i], name) {
			continue
		}
		preset, err := s.preset(name)
		if err != nil {
			return nil, err
		}
		file.Presets = append(file.Presets, preset)
	}
	return file, nil
}

// importPresets validates a whole preset file, then stores all of it or, on
// any conflict, none.
func (s *supervisor) importPresets(p presetParams) (any, error) {
	if len(p.Data) > MaxPresetFile {
		return nil, badRequest("preset file too large: %d bytes; the limit is %d", len(p.Data), MaxPresetFile)
	}
	file, err := decodePresetFile([]byte(p.Data))
	if err != nil {
		return nil, badRequest("invalid preset file: %v", err)
	}
	seen := map[string]bool{}
	for _, preset := range file.Presets {
		if seen[preset.Name] {
			return nil, badRequest("invalid preset file: preset %s appears twice", preset.Name)
		}
		seen[preset.Name] = true
		if err := s.checkPreset(preset); err != nil {
			return nil, err
		}
	}
	if err := s.store.ImportPresets(file.Presets, p.Replace); errors.Is(err, store.ErrConflict) {
		return nil, ipc.Errorf("conflict", "%s; nothing was imported (use --replace to overwrite)",
			strings.TrimSuffix(err.Error(), ": "+store.ErrConflict.Error()))
	} else if err != nil {
		return nil, err
	}
	return file.Presets, nil
}

// decodePresetFile checks the version before anything else, so that a file
// from a newer Suki is reported as such rather than as unknown fields.
func decodePresetFile(data []byte) (PresetFile, error) {
	var file PresetFile
	var header struct {
		Version *int `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return file, fmt.Errorf("invalid JSON: %w", err)
	}
	switch {
	case header.Version == nil:
		return file, fmt.Errorf(`missing "version"; add "version": %d`, PresetFileVersion)
	case *header.Version != PresetFileVersion:
		return file, fmt.Errorf("unsupported version %d; this suki reads version %d", *header.Version, PresetFileVersion)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&file); err != nil {
		return file, err // json.Unmarshal above rejected trailing data
	}
	if file.Presets == nil {
		return file, errors.New(`missing "presets"`)
	}
	return file, nil
}
