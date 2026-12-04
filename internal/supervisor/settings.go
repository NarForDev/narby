package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/transcript"
)

// TaskSettings are the provider and settings a task's next turns use.
type TaskSettings struct {
	Task     int64  `json:"task"`
	Provider string `json:"provider"`
	agent.Settings
}

// Label describes the provider and settings for people, such as
// "codex, model gpt-5, effort high" or "claude, its defaults".
func (s TaskSettings) Label() string {
	var parts []string
	for _, kv := range [][2]string{{"model", s.Model}, {"effort", s.Effort}, {"personality", s.Personality}} {
		if kv[1] != "" {
			parts = append(parts, kv[0]+" "+kv[1])
		}
	}
	if len(parts) == 0 {
		return transcript.Clean(s.Provider + ", its defaults")
	}
	return transcript.Clean(s.Provider + ", " + strings.Join(parts, ", "))
}

// settingsSetParams change a task's settings: a field left out keeps its
// value, and "" resets it to the provider's default.
type settingsSetParams struct {
	Task        int64   `json:"task"`
	Model       *string `json:"model"`
	Effort      *string `json:"effort"`
	Personality *string `json:"personality"`
}

type modelsParams struct {
	Provider string `json:"provider"` // every configured provider if ""
}

// ProviderModels is what one provider reports about its models. Listed is
// false if the provider cannot list them, and then any model name is passed
// on for the provider to accept or refuse; Error is set if listing failed.
type ProviderModels struct {
	Provider string        `json:"provider"`
	Listed   bool          `json:"listed"`
	Models   []agent.Model `json:"models"`
	Error    string        `json:"error,omitempty"`
}

func (s *supervisor) settingsHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"task.settings":     with(func(p taskParams) (any, error) { return s.taskSettings(p.Task) }),
		"task.settings.set": with(s.setTaskSettings),
		"provider.models":   with(s.providerModels),
	}
}

// checkSettings checks settings against the models p reports. Every value
// must be a plain name first. A provider that cannot list its models checks
// them itself if it can (agent.SettingsChecker); otherwise it is left to
// accept or refuse them.
func checkSettings(ctx context.Context, p agent.Provider, s agent.Settings) error {
	if err := agent.CheckNames(s); err != nil {
		return badRequest("%v", err)
	}
	if c, ok := p.(agent.SettingsChecker); ok {
		if err := c.CheckSettings(s); err != nil {
			return badRequest("%v", err)
		}
	}
	if s == (agent.Settings{}) {
		return nil // the provider's defaults: nothing to look up
	}
	models, err := p.Models(ctx)
	if errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list %s models: %w", p.Name(), err)
	}
	var model *agent.Model
	for i := range models {
		if s.Model != "" && models[i].ID == s.Model || s.Model == "" && models[i].Default {
			model = &models[i]
		}
	}
	if s.Model != "" && model == nil {
		ids := make([]string, len(models))
		for i, m := range models {
			ids[i] = transcript.Clean(m.ID)
		}
		return badRequest("%s has no model %q; choose one of: %s", p.Name(), s.Model, strings.Join(ids, ", "))
	}
	name := s.Model
	if model == nil {
		model = &agent.Model{}
		name = "the default model"
	} else if name == "" {
		name = "the default model (" + model.ID + ")"
	}
	if s.Effort != "" && !slices.Contains(model.Efforts, s.Effort) {
		return badRequest("%s %s does not accept effort %q; %s", p.Name(), name, s.Effort, choices(model.Efforts))
	}
	if s.Personality != "" && !slices.Contains(model.Personalities, s.Personality) {
		return badRequest("%s %s does not accept personality %q; %s", p.Name(), name, s.Personality, choices(model.Personalities))
	}
	return nil
}

func choices(valid []string) string {
	if len(valid) == 0 {
		return "it offers none"
	}
	return "choose one of: " + strings.Join(valid, ", ")
}

// taskSettings reads a task's settings without starting its conversation.
func (s *supervisor) taskSettings(id int64) (TaskSettings, error) {
	if _, err := s.store.Task(id); err != nil {
		return TaskSettings{}, fmt.Errorf("task %d: %w", id, err)
	}
	rec, ok, err := s.store.TaskSession(id)
	if err != nil {
		return TaskSettings{}, err
	}
	if !ok {
		return TaskSettings{Task: id, Provider: providers(s.cfg)[0].Name()}, nil
	}
	return TaskSettings{Task: id, Provider: rec.Provider, Settings: rec.Settings}, nil
}

func (s *supervisor) setTaskSettings(p settingsSetParams) (any, error) {
	if _, err := s.store.Task(p.Task); err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	provider, settings, err := s.agents.Settings(p.Task)
	if err != nil {
		return nil, err
	}
	for _, f := range []struct {
		value *string
		field *string
	}{{p.Model, &settings.Model}, {p.Effort, &settings.Effort}, {p.Personality, &settings.Personality}} {
		if f.value != nil {
			*f.field = *f.value
		}
	}
	settings, err = s.validSettings(provider, settings)
	if err != nil {
		return nil, err
	}
	if err := s.agents.SetSettings(p.Task, settings); err != nil {
		return nil, err
	}
	return TaskSettings{Task: p.Task, Provider: provider.Name(), Settings: settings}, nil
}

// validSettings trims and normalizes settings and checks them against
// provider, as every way of setting them must.
func (s *supervisor) validSettings(provider agent.Provider, settings agent.Settings) (agent.Settings, error) {
	settings.Model = strings.TrimSpace(settings.Model)
	settings.Effort = strings.TrimSpace(settings.Effort)
	settings.Personality = strings.TrimSpace(settings.Personality)
	if n, ok := provider.(agent.SettingsNormalizer); ok {
		settings = n.NormalizeSettings(settings)
	}
	// A personality profile is Narby's, not the provider's: the provider
	// checks the other settings.
	checked := settings
	if settings.Personality != "" {
		profile, err := s.personalityProfile(provider, settings.Personality)
		if err != nil {
			return settings, err
		}
		if profile {
			checked.Personality = ""
		}
	}
	ctx, cancel := context.WithTimeout(s.ops, codexTimeout)
	defer cancel()
	return settings, checkSettings(ctx, provider, checked)
}

// providerModels lists the models of one provider, or of every configured
// provider. Asked for one, a failure to list is an error; asked for all, it
// is reported with that provider.
func (s *supervisor) providerModels(p modelsParams) (any, error) {
	var chosen []agent.Provider
	for _, a := range providers(s.cfg) {
		if p.Provider == "" || a.Name() == p.Provider {
			chosen = append(chosen, a)
		}
	}
	if len(chosen) == 0 {
		return nil, badRequest("unknown provider %q; use %s", p.Provider, providerNames(s.cfg))
	}
	ctx, cancel := context.WithTimeout(s.ops, codexTimeout)
	defer cancel()
	out := make([]ProviderModels, len(chosen))
	for i, a := range chosen {
		out[i] = ProviderModels{Provider: a.Name(), Models: []agent.Model{}}
		models, err := a.Models(ctx)
		switch {
		case errors.Is(err, errors.ErrUnsupported):
		case err != nil && p.Provider != "":
			return nil, fmt.Errorf("list %s models: %w", a.Name(), err)
		case err != nil:
			out[i].Error = err.Error()
		default:
			out[i].Listed, out[i].Models = true, models
		}
	}
	return out, nil
}

func providerNames(cfg Config) string {
	var names []string
	for _, a := range providers(cfg) {
		names = append(names, a.Name())
	}
	return strings.Join(names, " or ")
}
