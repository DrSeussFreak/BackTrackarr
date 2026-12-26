package store

import (
	"context"
	"encoding/json"
	"time"
)

// Each Plex item carries its whole Plex record. Reading a show's episodes
// means opening and unpacking every one, which takes over a second for 400 of
// them on a slow disk. So a long show's episodes are also kept as one list,
// made in the background after the show was first asked for. The database drops
// a list itself when one of its episodes changes (the triggers in schema.sql).

const (
	longShow       = 30               // episodes; fewer are quick to read
	showListGap    = time.Second      // at least, between two lists
	showListsEvery = 10 * time.Minute // look for dropped lists
)

// onlyIDs is what is kept of a special's record: its ids tell it from an
// older one that had the same number.
func onlyIDs(raw []byte) []byte {
	var d struct {
		Guid json.RawMessage `json:"Guid,omitempty"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return nil
	}
	b, _ := json.Marshal(d)
	return b
}

func (s *Store) readShow(ctx context.Context, show string) ([]PlexEntry, error) {
	eps, err := s.plexEntries(ctx, `type='episode' AND grandparent_title=? ORDER BY parent_idx, idx, id`, show)
	for i := range eps {
		if eps[i].Season == 0 {
			eps[i].Raw = onlyIDs(eps[i].Raw)
		} else {
			eps[i].Raw = nil
		}
	}
	return eps, err
}

// showList is a show's episodes, from its list when there is one.
func (s *Store) showList(ctx context.Context, show string) ([]PlexEntry, error) {
	var packed []byte
	if s.DB.QueryRowContext(ctx, `SELECT list FROM plex_show_lists WHERE show=? AND list IS NOT NULL`, show).Scan(&packed) == nil {
		var eps []PlexEntry
		if b, err := unpack(packed); err == nil && json.Unmarshal(b, &eps) == nil {
			return eps, nil
		}
	}
	eps, err := s.readShow(ctx, show)
	if err == nil && len(eps) >= longShow {
		select {
		case s.longShows <- show:
		default: // plenty waiting; the next visit asks again
		}
	}
	return eps, err
}

// KeepShowLists makes every long show's list, and again when it was dropped,
// until ctx ends. A show someone just opened goes first.
func (s *Store) KeepShowLists(ctx context.Context) {
	todo := s.showNames(ctx, `SELECT grandparent_title FROM plex_items INDEXED BY plex_items_show
		WHERE type='episode' AND grandparent_title<>'' GROUP BY 1 HAVING COUNT(*)>=?`, longShow)
	again := time.NewTicker(showListsEvery)
	defer again.Stop()
	for {
		var show string
		select {
		case show = <-s.longShows:
		default:
			if len(todo) > 0 {
				show, todo = todo[0], todo[1:]
				break
			}
			select {
			case <-ctx.Done():
				return
			case show = <-s.longShows:
			case <-again.C:
				todo = s.showNames(ctx, `SELECT show FROM plex_show_lists WHERE list IS NULL`)
				continue
			}
		}
		start := time.Now()
		made, _ := s.makeShowList(ctx, show) // without one, the episodes are read one by one
		if !made {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(max(showListGap, 2*time.Since(start))): // others get their turn
		}
	}
}

func (s *Store) showNames(ctx context.Context, q string, args ...any) (out []string) {
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var show string
		if rows.Scan(&show) == nil {
			out = append(out, show)
		}
	}
	return out
}

// makeShowList reports whether it had to read the show.
func (s *Store) makeShowList(ctx context.Context, show string) (bool, error) {
	if _, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO plex_show_lists(show) VALUES(?)`, show); err != nil {
		return false, err
	}
	var rev int64
	var have bool
	if err := s.DB.QueryRowContext(ctx, `SELECT rev, list IS NOT NULL FROM plex_show_lists WHERE show=?`, show).Scan(&rev, &have); err != nil || have {
		return false, err
	}
	eps, err := s.readShow(ctx, show)
	if err != nil {
		return true, err
	}
	if len(eps) < longShow {
		_, err = s.DB.ExecContext(ctx, `DELETE FROM plex_show_lists WHERE show=? AND rev=?`, show, rev)
		return true, err
	}
	b, err := json.Marshal(eps)
	if err != nil {
		return true, err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE plex_show_lists SET list=? WHERE show=? AND rev=?`, pack(b), show, rev)
	return true, err
}

// PlexRecord is Plex's own description of one item, as JSON; nil without one.
func (s *Store) PlexRecord(ctx context.Context, serverID, ratingKey string) []byte {
	var data []byte
	if s.DB.QueryRowContext(ctx, `SELECT data FROM plex_items WHERE server_id=? AND rating_key=?`, serverID, ratingKey).Scan(&data) != nil {
		return nil
	}
	raw, _ := unpack(data)
	return raw
}
