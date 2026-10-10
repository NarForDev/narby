package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Preset is a named choice of provider and settings for a task's turns. It
// holds no credentials; its JSON form is what preset files contain.
type Preset struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Settings
	Description string `json:"description"`
}

const presetColumns = `name, provider, model, effort, personality, description`

func (p *Preset) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&p.Name, &p.Provider, &p.Model, &p.Effort, &p.Personality, &p.Description)
}

// AddPreset stores a preset; ErrConflict if the name is taken.
func (s *Store) AddPreset(p Preset) error {
	return s.ImportPresets([]Preset{p}, false)
}

// ImportPresets stores every preset or, on any error, none. A preset whose
// name is taken replaces the existing one if replace is set; otherwise it is
// an ErrConflict naming it.
func (s *Store) ImportPresets(presets []Preset, replace bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := `INSERT INTO presets (` + presetColumns + `) VALUES (?, ?, ?, ?, ?, ?)`
	if replace {
		query += ` ON CONFLICT (name) DO UPDATE SET provider = excluded.provider, model = excluded.model,
			effort = excluded.effort, personality = excluded.personality, description = excluded.description`
	}
	for _, p := range presets {
		if _, err := tx.Exec(query, p.Name, p.Provider, p.Model, p.Effort, p.Personality, p.Description); err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return fmt.Errorf("a preset named %s already exists: %w", p.Name, ErrConflict)
			}
			return err
		}
	}
	return tx.Commit()
}

// Preset returns the preset with name.
func (s *Store) Preset(name string) (Preset, error) {
	var p Preset
	err := p.scan(s.db.QueryRow(`SELECT `+presetColumns+` FROM presets WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// Presets returns every preset by name.
func (s *Store) Presets() ([]Preset, error) {
	rows, err := s.db.Query(`SELECT ` + presetColumns + ` FROM presets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	presets := []Preset{}
	for rows.Next() {
		var p Preset
		if err := p.scan(rows); err != nil {
			return nil, err
		}
		presets = append(presets, p)
	}
	return presets, rows.Err()
}

// RemovePreset deletes a preset; ErrNotFound if there is none.
func (s *Store) RemovePreset(name string) error {
	result, err := s.db.Exec(`DELETE FROM presets WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
