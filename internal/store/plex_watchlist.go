package store

import (
	"context"
	"strconv"
)

// WatchlistForPlex lists the main watchlist's titles (not other lists),
// oldest first, without the watched lookups WatchItems does.
func (s *Store) WatchlistForPlex(ctx context.Context) ([]WatchItem, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, kind, title, year, COALESCE(imdb,''), COALESCE(tmdb,0), COALESCE(tvdb,0), added_at
		FROM watch_items WHERE list_id=0 AND removed_at IS NULL ORDER BY added_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WatchItem
	for rows.Next() {
		var w WatchItem
		if err := rows.Scan(&w.ID, &w.Kind, &w.Title, &w.Year, &w.IMDB, &w.TMDB, &w.TVDB, &w.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// WatchlistStamp changes whenever a title is added to or comes back on the
// main watchlist, or one is removed. It is cheap enough to ask every minute.
func (s *Store) WatchlistStamp(ctx context.Context) string {
	var n, last, removed int64
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(added_at),0), COALESCE(MAX(removed_at),0) FROM watch_items WHERE list_id=0`).
		Scan(&n, &last, &removed)
	return strconv.FormatInt(n, 10) + "|" + strconv.FormatInt(last, 10) + "|" + strconv.FormatInt(removed, 10)
}
