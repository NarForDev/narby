package codex

import (
	"context"
	"fmt"
)

// Model is one model Codex offers, as model/list reports it.
type Model struct {
	ID                        string         `json:"id"`
	DisplayName               string         `json:"displayName"`
	IsDefault                 bool           `json:"isDefault"`
	DefaultReasoningEffort    string         `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []EffortOption `json:"supportedReasoningEfforts"`
}

// EffortOption is a reasoning effort a model accepts.
type EffortOption struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

type modelListParams struct {
	Cursor *string `json:"cursor,omitempty"`
}

type modelListResponse struct {
	Data       []Model `json:"data"`
	NextCursor *string `json:"nextCursor"`
}

// maxModelPages bounds how many pages Models reads.
const maxModelPages = 100

// Models lists the models Codex shows in its own picker, following pages
// until Codex reports no more. A cursor seen before, or too many pages, is
// an error rather than an endless loop.
func (s *Server) Models(ctx context.Context) ([]Model, error) {
	var all []Model
	var cursor *string
	seen := map[string]bool{}
	for range maxModelPages {
		var r modelListResponse
		if err := s.Call(ctx, "model/list", modelListParams{Cursor: cursor}, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Data...)
		if r.NextCursor == nil || *r.NextCursor == "" {
			return all, nil
		}
		if seen[*r.NextCursor] {
			return nil, fmt.Errorf("model/list repeated the page cursor %q", *r.NextCursor)
		}
		seen[*r.NextCursor] = true
		cursor = r.NextCursor
	}
	return nil, fmt.Errorf("model/list returned more than %d pages", maxModelPages)
}
