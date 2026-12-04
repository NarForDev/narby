package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

// maxPersonality bounds a personality profile's instructions.
const maxPersonality = 8 << 10

type personalityParams struct {
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
}

func (s *supervisor) personalityHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"personality.add":    with(s.addPersonality),
		"personality.list":   func(json.RawMessage) (any, error) { return s.store.Personalities() },
		"personality.show":   with(s.showPersonality),
		"personality.remove": with(s.removePersonality),
	}
}

func (s *supervisor) addPersonality(p personalityParams) (any, error) {
	// The name is a personality setting, so it follows the same rules.
	if err := agent.CheckNames(agent.Settings{Personality: p.Name}); err != nil || p.Name == "" {
		return nil, badRequest("personality names are 1 to 32 lowercase letters, digits, '_' or '-', starting with a letter or digit")
	}
	text := strings.TrimSpace(p.Instructions)
	if text == "" || len(text) > maxPersonality {
		return nil, badRequest("a personality's instructions must be 1 to %d bytes", maxPersonality)
	}
	profile, err := s.store.AddPersonality(p.Name, text, time.Now())
	if errors.Is(err, store.ErrConflict) {
		return nil, ipc.Errorf("conflict", "a personality named %s already exists; remove it first with `narby personality rm %s`", p.Name, p.Name)
	}
	return profile, err
}

func (s *supervisor) showPersonality(p personalityParams) (any, error) {
	profile, err := s.store.Personality(p.Name)
	if err != nil {
		return nil, fmt.Errorf("personality %s: %w", p.Name, err)
	}
	return profile, nil
}

// removePersonality deletes a profile. Tasks and presets that name it keep
// the name; their turns then fail until the setting is changed or a
// profile with that name is added again.
func (s *supervisor) removePersonality(p personalityParams) (any, error) {
	profile, err := s.store.Personality(p.Name)
	if err == nil {
		err = s.store.RemovePersonality(p.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("personality %s: %w", p.Name, err)
	}
	return profile, nil
}

// personalityProfile reports whether name is a personality profile, which
// the provider must be able to take. A provider that takes profiles offers
// no personalities of its own, so for it a name that is not a profile is a
// missing profile.
func (s *supervisor) personalityProfile(provider agent.Provider, name string) (bool, error) {
	_, err := s.store.Personality(name)
	if errors.Is(err, store.ErrNotFound) && agent.TakesTurnOptions(provider) {
		return false, missingProfile(name)
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil // left to the provider's own personalities
	}
	if err != nil {
		return false, err
	}
	if !agent.TakesTurnOptions(provider) {
		return false, badRequest("%s cannot take personality profiles", provider.Name())
	}
	return true, nil
}

// missingProfile is the error for a personality setting that names no
// profile, such as one removed after the setting was made.
func missingProfile(name string) error {
	return ipc.Errorf("not_found", "personality profile %q not found; add it with `narby personality add %s` or clear the personality setting", name, name)
}
