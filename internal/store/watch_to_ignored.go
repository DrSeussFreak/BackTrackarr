package store

import (
	"context"
	"time"
)

// MoveImportedWatchToIgnored takes every title still on the watchlist or a
// list that came from source (e.g. "trakt") off it, and puts it on each
// person's ignored recommendations instead. Removed items stay removed: the
// import that brought them doesn't add them back. Lists from that source
// left empty are deleted. It returns how many titles moved.
func (s *Store) MoveImportedWatchToIgnored(ctx context.Context, source string, users []string) (int, error) {
	type item struct {
		id          int64
		kind, title string
		year        int
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, kind, title, year FROM watch_items WHERE source = ? AND removed_at IS NULL`, source)
	if err != nil {
		return 0, err
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.kind, &it.title, &it.year); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	// In batches: tens of thousands of rows in one transaction would hold
	// the write lock long enough to stall pages and new plays.
	const batch = 500
	moved := 0
	now := time.Now().Unix()
	defer func() {
		if moved > 0 {
			s.changed(ctx)
		}
	}()
	for from := 0; from < len(items); from += batch {
		part := items[from:min(from+batch, len(items))]
		err := s.InTx(ctx, func(ctx context.Context) error {
			for _, it := range part {
				for _, u := range users {
					if _, err := s.q(ctx).ExecContext(ctx, `INSERT INTO rec_ignores(user,kind,norm,title,year,created_at,reason) VALUES(?,?,?,?,?,?,'ignore')
						ON CONFLICT(user,kind,norm) DO NOTHING`, u, it.kind, NormTitle(it.title), it.title, ni(it.year), now); err != nil {
						return err
					}
				}
				if _, err := s.q(ctx).ExecContext(ctx, `UPDATE watch_items SET removed_at = ? WHERE id = ?`, now, it.id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return moved, err
		}
		moved += len(part)
		// A gap between batches, so a waiting writer (a Plex scan, a new
		// play) gets the lock instead of queueing behind every batch.
		select {
		case <-ctx.Done():
			return moved, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM watch_lists WHERE source = ?
		AND NOT EXISTS (SELECT 1 FROM watch_items w WHERE w.list_id = watch_lists.id AND w.removed_at IS NULL)`, source)
	return moved, err
}

// RecPeople are everyone who has had recommendations made or set aside.
func (s *Store) RecPeople(ctx context.Context) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT user FROM rec_runs UNION SELECT user FROM rec_ignores`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
