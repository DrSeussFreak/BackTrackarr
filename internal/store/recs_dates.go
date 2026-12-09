package store

import "context"

// AsidePlay is a play added by hand, as "Already watched" adds them.
type AsidePlay struct {
	ID, At                int64
	Season, Episode, Year int
}

// ManualPlaysAround lists one person's hand-added plays of a movie, or of a
// show's episodes, made within a day of at: the plays an "Already watched"
// pressed then would have added.
func (s *Store) ManualPlaysAround(ctx context.Context, user, kind, title string, year int, at int64) ([]AsidePlay, error) {
	q := `SELECT p.id, p.watched_at, COALESCE(m.season,0), COALESCE(m.episode,0), COALESCE(m.year,0)
		FROM media m INDEXED BY media_title JOIN plays p ON p.media_id = m.id
		WHERE m.kind = 'movie' AND m.title = ? AND (? = 0 OR m.year = ?)
		AND p.user = ? AND p.source = 'manual' AND p.watched_at BETWEEN ? AND ?`
	args := []any{title, year, year, user, at - 86400, at + 86400}
	if kind != "movie" {
		q = `SELECT p.id, p.watched_at, COALESCE(m.season,0), COALESCE(m.episode,0), COALESCE(m.year,0)
		FROM media m INDEXED BY media_show_title JOIN plays p ON p.media_id = m.id
		WHERE m.show_title = ? AND m.kind = 'episode'
		AND p.user = ? AND p.source = 'manual' AND p.watched_at BETWEEN ? AND ?`
		args = []any{title, user, at - 86400, at + 86400}
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AsidePlay
	for rows.Next() {
		var p AsidePlay
		if err := rows.Scan(&p.ID, &p.At, &p.Season, &p.Episode, &p.Year); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MovePlay changes when a play happened. It reports false when the person
// already has a play of that title at that moment, and leaves it alone.
func (s *Store) MovePlay(ctx context.Context, id, at int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE OR IGNORE plays SET watched_at = ? WHERE id = ?`, at, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.changed(ctx)
	}
	return n > 0, nil
}
