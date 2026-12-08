package store

import (
	"context"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// ManualSource marks plays someone recorded by hand ("Mark as watched").
// They are always kept, even when a play at that time was removed before.
const ManualSource = "manual"

// PlaySel picks plays to remove: one item's, or a show's (optionally one
// season, or one episode). Season and Episode are -1 for "any".
type PlaySel struct {
	MediaID int64
	Show    string
	Season  int
	Episode int
	User    string
}

// SelectPlays lists the plays a selection covers, oldest first.
func (s *Store) SelectPlays(ctx context.Context, sel PlaySel) ([]PlayRow, error) {
	if sel.MediaID > 0 {
		rows, err := s.DB.QueryContext(ctx, `SELECT `+playCols+` FROM plays p JOIN media m ON m.id=p.media_id
			WHERE p.media_id=? AND p.user=? ORDER BY p.watched_at, p.id`, sel.MediaID, sel.User)
		if err != nil {
			return nil, err
		}
		return scanPlays(rows)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+playCols+` FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='episode' AND m.show_title=?1 AND (?2<0 OR m.season=?2) AND (?3<0 OR m.episode=?3) AND p.user=?4
		ORDER BY m.season, m.episode, p.watched_at, p.id`, sel.Show, sel.Season, sel.Episode, sel.User)
	if err != nil {
		return nil, err
	}
	return scanPlays(rows)
}

// PlaysByID reads plays with their media, in the order of ids. Ids that
// aren't there are left out.
func (s *Store) PlaysByID(ctx context.Context, ids []int64) ([]PlayRow, error) {
	out := make([]PlayRow, 0, len(ids))
	for _, id := range ids {
		rows, err := s.DB.QueryContext(ctx, `SELECT `+playCols+` FROM plays p JOIN media m ON m.id=p.media_id WHERE p.id=?`, id)
		if err != nil {
			return nil, err
		}
		got, err := scanPlays(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

// HasPlayOf reports whether the person still has a play of this movie or
// episode (an episode can be recorded under more than one entry).
func (s *Store) HasPlayOf(ctx context.Context, user string, m model.Media) bool {
	var x int
	err := s.DB.QueryRowContext(ctx, `SELECT 1 FROM plays p JOIN media m ON m.id=p.media_id
		WHERE p.user=?1 AND (p.media_id=?2 OR (?3='episode' AND m.kind='episode' AND ?4<>'' AND m.show_title=?4 AND m.season=?5 AND m.episode=?6)) LIMIT 1`,
		user, m.ID, m.Kind, m.ShowTitle, m.Season, m.Episode).Scan(&x)
	return err == nil
}

// DeletePlay removes one play from history, and remembers it so an import
// doesn't bring it back.
func (s *Store) DeletePlay(ctx context.Context, id int64) error {
	_, err := s.DeletePlays(ctx, []int64{id})
	return err
}

// DeletePlays removes plays from history, remembering each one so imports
// and scans don't add it again. It returns how many were removed.
func (s *Store) DeletePlays(ctx context.Context, ids []int64) (int, error) {
	n := 0
	now := time.Now().Unix()
	err := s.InTx(ctx, func(ctx context.Context) error {
		for _, id := range ids {
			if _, err := s.q(ctx).ExecContext(ctx, `INSERT OR IGNORE INTO removed_plays(media_id,user,watched_at,removed_at)
				SELECT media_id, user, watched_at, ? FROM plays WHERE id=?`, now, id); err != nil {
				return err
			}
			res, err := s.q(ctx).ExecContext(ctx, `DELETE FROM plays WHERE id=?`, id)
			if err != nil {
				return err
			}
			k, _ := res.RowsAffected()
			n += int(k)
		}
		return nil
	})
	if n > 0 {
		s.changed(ctx)
	}
	return n, err
}

// wasRemoved reports whether a play in this window was removed on purpose.
func (s *Store) wasRemoved(ctx context.Context, mediaID int64, user string, from, to int64) bool {
	var x int
	return s.q(ctx).QueryRowContext(ctx, `SELECT 1 FROM removed_plays WHERE media_id=? AND user=? AND watched_at BETWEEN ? AND ? LIMIT 1`,
		mediaID, user, from, to).Scan(&x) == nil
}
