package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Changes to the watchlist and lists made in Frontarr. Each comes with the
// time it was made there, so the newest change to a title wins, and the same
// change sent twice (Frontarr retries until it is taken) changes nothing.

// ErrNoWatchList is returned for a list that no longer exists.
var ErrNoWatchList = errors.New("that list no longer exists")

// ErrNewerHere is returned when the title was changed here after the change
// that was sent, so what is here stays.
var ErrNewerHere = errors.New("it was changed here later")

// ApplyWatchEvent adds (op "add") or removes (op "remove") a title on the
// watchlist (listID 0) or a list, unless something newer happened to that
// title here already (ErrNewerHere). changed is false when nothing needed doing.
func (s *Store) ApplyWatchEvent(ctx context.Context, listID int64, op string, it WatchItem, at int64) (changed bool, err error) {
	if now := time.Now().Unix(); at <= 0 || at > now {
		at = now
	}
	if it.Title == "" || (it.Kind != "movie" && it.Kind != "show") {
		return false, ErrBadWatchItem
	}
	if listID != 0 {
		if _, ok := s.WatchListByID(ctx, listID); !ok {
			return false, ErrNoWatchList
		}
	}
	norm := NormTitle(it.Title)
	var id, added int64
	var removed sql.NullInt64
	switch op {
	case "add":
		err = s.DB.QueryRowContext(ctx, `SELECT id, added_at, removed_at FROM watch_items WHERE list_id=? AND kind=? AND norm=? AND year=?`,
			listID, it.Kind, norm, it.Year).Scan(&id, &added, &removed)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if err == nil && !removed.Valid {
			return false, nil // already there
		}
		if err == nil && removed.Int64 > at {
			return false, ErrNewerHere // taken off here after it was added there
		}
		it.ListID, it.Source, it.AddedAt = listID, "frontarr", at
		_, changed, err = s.AddWatchItem(ctx, it)
		return changed, err
	case "remove":
		err = s.DB.QueryRowContext(ctx, `SELECT id, added_at FROM watch_items WHERE list_id=?1 AND kind=?2 AND norm=?3 AND (year=?4 OR ?4=0 OR year=0) AND removed_at IS NULL ORDER BY year=?4 DESC LIMIT 1`,
			listID, it.Kind, norm, it.Year).Scan(&id, &added)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if added > at {
			return false, ErrNewerHere // put back here after it was taken off there
		}
		res, err := s.DB.ExecContext(ctx, `UPDATE watch_items SET removed_at=? WHERE id=? AND removed_at IS NULL`, at, id)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		return n > 0, nil
	}
	return false, errors.New("op is add or remove")
}

// WatchItemsPlain lists what is on the watchlist or a list now, oldest first,
// without the plays (for Frontarr's copy).
func (s *Store) WatchItemsPlain(ctx context.Context, listID int64) ([]WatchItem, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, list_id, kind, title, year, COALESCE(imdb,''), COALESCE(tmdb,0), COALESCE(tvdb,0), source, added_at
		FROM watch_items WHERE list_id=? AND removed_at IS NULL ORDER BY added_at, id`, listID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WatchItem{}
	for rows.Next() {
		var w WatchItem
		if err := rows.Scan(&w.ID, &w.ListID, &w.Kind, &w.Title, &w.Year, &w.IMDB, &w.TMDB, &w.TVDB, &w.Source, &w.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
