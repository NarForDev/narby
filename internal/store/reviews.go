package store

import "time"

// Review records that a task's file was reviewed with the content Blob.
type Review struct {
	Path       string    `json:"path"`
	Blob       string    `json:"blob"` // "" for a deleted file
	ReviewedAt time.Time `json:"reviewed_at"`
}

// MarkReviewed records reviews of a task's files, replacing earlier ones.
func (s *Store) MarkReviewed(taskID int64, reviews []Review) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range reviews {
		if _, err := tx.Exec(`INSERT INTO reviewed_files (task_id, path, blob, reviewed_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (task_id, path) DO UPDATE SET blob = excluded.blob, reviewed_at = excluded.reviewed_at`,
			taskID, r.Path, r.Blob, ms(r.ReviewedAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Reviews returns a task's file reviews by path.
func (s *Store) Reviews(taskID int64) (map[string]Review, error) {
	rows, err := s.db.Query(`SELECT path, blob, reviewed_at FROM reviewed_files WHERE task_id = ?`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reviews := map[string]Review{}
	for rows.Next() {
		var r Review
		var at int64
		if err := rows.Scan(&r.Path, &r.Blob, &at); err != nil {
			return nil, err
		}
		r.ReviewedAt = time.UnixMilli(at)
		reviews[r.Path] = r
	}
	return reviews, rows.Err()
}
