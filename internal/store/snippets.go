package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Snippet is a named, reusable prompt.
type Snippet struct {
	Name      string    `json:"name"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// AddSnippet stores a snippet; ErrConflict if the name is taken.
func (s *Store) AddSnippet(name, body string, now time.Time) (Snippet, error) {
	if _, err := s.db.Exec(`INSERT INTO snippets (name, body, created_at) VALUES (?, ?, ?)`, name, body, ms(now)); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Snippet{}, ErrConflict
		}
		return Snippet{}, err
	}
	return Snippet{Name: name, Body: body, CreatedAt: time.UnixMilli(ms(now))}, nil
}

// Snippet returns the snippet with name.
func (s *Store) Snippet(name string) (Snippet, error) {
	var sn Snippet
	var created int64
	err := s.db.QueryRow(`SELECT name, body, created_at FROM snippets WHERE name = ?`, name).Scan(&sn.Name, &sn.Body, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return sn, ErrNotFound
	}
	sn.CreatedAt = time.UnixMilli(created)
	return sn, err
}

// Snippets returns the snippets whose name or body contains query, ignoring
// case, by name.
func (s *Store) Snippets(query string) ([]Snippet, error) {
	rows, err := s.db.Query(`SELECT name, body, created_at FROM snippets
		WHERE instr(lower(name || ' ' || body), lower(?)) > 0 ORDER BY name`, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	snippets := []Snippet{}
	for rows.Next() {
		var sn Snippet
		var created int64
		if err := rows.Scan(&sn.Name, &sn.Body, &created); err != nil {
			return nil, err
		}
		sn.CreatedAt = time.UnixMilli(created)
		snippets = append(snippets, sn)
	}
	return snippets, rows.Err()
}

// RemoveSnippet deletes a snippet; ErrNotFound if there is none.
func (s *Store) RemoveSnippet(name string) error {
	result, err := s.db.Exec(`DELETE FROM snippets WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
