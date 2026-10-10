package supervisor

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/NarForDev/suki/internal/agent"
)

// checkSettings rejects settings p does not offer. A provider that cannot
// list its models accepts any; its turns fail if it cannot apply them.
func checkSettings(ctx context.Context, p agent.Provider, s agent.Settings) error {
	models, err := p.Models(ctx)
	if errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return err
	}
	i := slices.IndexFunc(models, func(m agent.Model) bool {
		if s.Model == "" {
			return m.Default
		}
		return m.ID == s.Model
	})
	if i < 0 && s.Model != "" {
		ids := make([]string, len(models))
		for j, m := range models {
			ids[j] = m.ID
		}
		return badRequest("%s has no model %q; choose from: %s", p.Name(), s.Model, choices(ids))
	}
	var m agent.Model // the default model, if p names none, accepts no settings
	if i >= 0 {
		m = models[i]
	}
	name := m.ID
	if name == "" {
		name = "the default model"
	}
	if s.Effort != "" && !slices.Contains(m.Efforts, s.Effort) {
		return badRequest("%s does not take effort %q; choose from: %s", name, s.Effort, choices(m.Efforts))
	}
	if s.Personality != "" && !slices.Contains(m.Personalities, s.Personality) {
		return badRequest("%s does not take personality %q; choose from: %s", name, s.Personality, choices(m.Personalities))
	}
	return nil
}

func choices(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}
