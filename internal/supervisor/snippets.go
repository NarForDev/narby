package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
)

var snippetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

type snippetParams struct {
	Name  string `json:"name"`
	Body  string `json:"body"`
	Query string `json:"query"`
}

func (s *supervisor) snippetHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"snippet.add":    with(s.addSnippet),
		"snippet.list":   with(func(p snippetParams) (any, error) { return s.store.Snippets(p.Query) }),
		"snippet.show":   with(s.showSnippet),
		"snippet.remove": with(s.removeSnippet),
	}
}

func (s *supervisor) addSnippet(p snippetParams) (any, error) {
	if !snippetName.MatchString(p.Name) {
		return nil, badRequest("snippet names are 1 to 40 letters, digits, '.', '_' or '-', starting with a letter or digit")
	}
	if strings.TrimSpace(p.Body) == "" || len(p.Body) > maxPrompt {
		return nil, badRequest("a snippet must be 1 to %d bytes", maxPrompt)
	}
	sn, err := s.store.AddSnippet(p.Name, p.Body, time.Now())
	if errors.Is(err, store.ErrConflict) {
		return nil, ipc.Errorf("conflict", "a snippet named %s already exists; remove it first with `narby snippet rm %s`", p.Name, p.Name)
	}
	return sn, err
}

func (s *supervisor) showSnippet(p snippetParams) (any, error) {
	sn, err := s.store.Snippet(p.Name)
	if err != nil {
		return nil, fmt.Errorf("snippet %s: %w", p.Name, err)
	}
	return sn, nil
}

func (s *supervisor) removeSnippet(p snippetParams) (any, error) {
	sn, err := s.store.Snippet(p.Name)
	if err == nil {
		err = s.store.RemoveSnippet(p.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("snippet %s: %w", p.Name, err)
	}
	return sn, nil
}
