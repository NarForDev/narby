package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestSnippets(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	if _, err := s.AddSnippet("review", "Review {{file}} for bugs", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSnippet("Tests", "Add tests", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSnippet("review", "again", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	if sn, err := s.Snippet("review"); err != nil || sn.Body != "Review {{file}} for bugs" || !sn.CreatedAt.Equal(now.Truncate(1e6)) {
		t.Fatalf("snippet: %+v %v", sn, err)
	}
	if _, err := s.Snippet("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	for query, want := range map[string]int{"": 2, "BUGS": 1, "test": 1, "zzz": 0} {
		if list, err := s.Snippets(query); err != nil || len(list) != want {
			t.Errorf("%q: %+v %v", query, list, err)
		}
	}
	must(t, s.RemoveSnippet("review"))
	if err := s.RemoveSnippet("review"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
}
