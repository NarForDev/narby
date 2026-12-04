package codex

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/codex/codextest"
)

func TestModelsFollowsPages(t *testing.T) {
	s := start(t, codextest.Options{}, nil)
	models, err := s.Models(context.Background())
	if err != nil || len(models) != 2 || models[0].ID != "gpt-fake" || models[1].ID != "gpt-fake-mini" {
		t.Fatalf("models %+v %v", models, err)
	}
}

// TestModelsStopsOnARepeatedCursor: a server that keeps returning the same
// cursor is an error, not an endless loop.
func TestModelsStopsOnARepeatedCursor(t *testing.T) {
	s := start(t, codextest.Options{ModelCursor: "again"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.Models(ctx); err == nil || !strings.Contains(err.Error(), "repeated the page cursor") {
		t.Fatalf("err %v", err)
	}
}
