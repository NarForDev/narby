package roadmap

import (
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed features.json
var catalog []byte

type Feature struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Delivery    string `json:"delivery"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

// Search matches names and implementation notes without changing catalog order.
func Search(query string) ([]Feature, error) {
	var features []Feature
	if err := json.Unmarshal(catalog, &features); err != nil {
		return nil, err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	matches := make([]Feature, 0, len(features))
	for _, feature := range features {
		if query == "" || strings.Contains(strings.ToLower(feature.Name+" "+feature.Description), query) {
			matches = append(matches, feature)
		}
	}
	return matches, nil
}
