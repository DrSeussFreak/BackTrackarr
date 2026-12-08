package store

import (
	"context"
	"strings"
)

// FollowedTitles is every show someone has watched an episode of plus every
// title on the watchlist, in lower case. user "" means anyone. It walks the
// show index and checks each show for a play, instead of joining every play,
// and is kept until plays change, so the calendar stays quick on a long
// history and a small page cache.
func (s *Store) FollowedTitles(ctx context.Context, user string) (map[string]bool, error) {
	user = s.canonical(ctx, user)
	s.followedMu.Lock()
	if s.followedC == nil {
		s.followedC = map[string]*genCache[map[string]bool]{}
	}
	c := s.followedC[user]
	if c == nil {
		c = &genCache[map[string]bool]{}
		s.followedC[user] = c
	}
	s.followedMu.Unlock()
	return c.get(ctx, s, func(ctx context.Context) (map[string]bool, error) {
		return s.loadFollowed(ctx, user)
	})
}

func (s *Store) loadFollowed(ctx context.Context, user string) (map[string]bool, error) {
	out := map[string]bool{}
	q := `SELECT DISTINCT m.show_title FROM media m INDEXED BY media_show_title
		WHERE m.show_title IS NOT NULL AND m.kind='episode'
		AND EXISTS (SELECT 1 FROM plays p WHERE p.media_id=m.id)`
	args := []any{}
	if user != "" {
		q = `SELECT DISTINCT m.show_title FROM media m INDEXED BY media_show_title
		WHERE m.show_title IS NOT NULL AND m.kind='episode'
		AND EXISTS (SELECT 1 FROM plays p WHERE p.user=? AND p.media_id=m.id)`
		args = append(args, user)
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return nil, err
		}
		out[strings.ToLower(t)] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.DB.QueryContext(ctx, `SELECT title FROM watch_items WHERE list_id=0 AND removed_at IS NULL`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return nil, err
		}
		out[strings.ToLower(t)] = true
	}
	rows.Close()
	return out, rows.Err()
}
