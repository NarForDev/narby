package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Personality is a named instruction profile, delivered to a task's agent
// through its provider's instruction channel when the task's personality
// setting names it.
type Personality struct {
	Name         string    `json:"name"`
	Instructions string    `json:"instructions"`
	CreatedAt    time.Time `json:"created_at"`
}

// AddPersonality stores a profile; ErrConflict if the name is taken.
func (s *Store) AddPersonality(name, instructions string, now time.Time) (Personality, error) {
	if _, err := s.db.Exec(`INSERT INTO personalities (name, instructions, created_at) VALUES (?, ?, ?)`,
		name, instructions, ms(now)); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Personality{}, ErrConflict
		}
		return Personality{}, err
	}
	return Personality{Name: name, Instructions: instructions, CreatedAt: time.UnixMilli(ms(now))}, nil
}

// Personality returns the profile with name; ErrNotFound if there is none.
func (s *Store) Personality(name string) (Personality, error) {
	p := Personality{Name: name}
	var created int64
	err := s.db.QueryRow(`SELECT instructions, created_at FROM personalities WHERE name = ?`, name).Scan(&p.Instructions, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	p.CreatedAt = time.UnixMilli(created)
	return p, err
}

// Personalities returns every profile by name.
func (s *Store) Personalities() ([]Personality, error) {
	rows, err := s.db.Query(`SELECT name, instructions, created_at FROM personalities ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Personality{}
	for rows.Next() {
		var p Personality
		var created int64
		if err := rows.Scan(&p.Name, &p.Instructions, &created); err != nil {
			return nil, err
		}
		p.CreatedAt = time.UnixMilli(created)
		out = append(out, p)
	}
	return out, rows.Err()
}

// RemovePersonality deletes a profile; ErrNotFound if there is none.
func (s *Store) RemovePersonality(name string) error {
	result, err := s.db.Exec(`DELETE FROM personalities WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
