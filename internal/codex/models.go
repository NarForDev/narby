package codex

import "context"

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

// Models lists the models Codex shows in its own picker, following pages
// until Codex reports no more.
func (s *Server) Models(ctx context.Context) ([]Model, error) {
	var all []Model
	var cursor *string
	for {
		var r modelListResponse
		if err := s.Call(ctx, "model/list", modelListParams{Cursor: cursor}, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Data...)
		if r.NextCursor == nil || *r.NextCursor == "" {
			return all, nil
		}
		cursor = r.NextCursor
	}
}
