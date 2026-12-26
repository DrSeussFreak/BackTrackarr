package store

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
)

// plexSearchSQL finds the titles of one type in the copy of Plex. The index
// holds all it reads, so no item's whole Plex record is opened. The last
// column says it is recorded here under the same Plex id, as most are.
const plexSearchSQL = `SELECT id, title, COALESCE(year,0), COALESCE(guid,''), COALESCE(grandparent_title,''), COALESCE(section_id,''),
	guid<>'' AND EXISTS(SELECT 1 FROM media WHERE plex_guid=plex_items.guid)
	FROM plex_items INDEXED BY plex_items_report
	WHERE deleted_at IS NULL AND type=?1 AND title LIKE ?2 ESCAPE '\'
	AND (?4='' OR section_id IS NULL OR section_id NOT IN (SELECT value FROM json_each(?4)))
	ORDER BY lower(title)=?3 DESC, substr(lower(title),1,length(?3))=?3 DESC, title, year`

// searchPlex adds what is in Plex but has no record here: nobody played,
// rated or listed it yet. Titles only in the hidden libraries, and those
// gone from Plex, are left out. have is what was found already.
func (s *Store) searchPlex(ctx context.Context, kind, q string, limit int, hidden []string, have []SearchHit) ([]SearchHit, error) {
	if kind == "episode" && len([]rune(q)) < 3 {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, plexSearchSQL, kind, likeArg(q), strings.ToLower(q), hiddenJSON(hidden))
	if err != nil {
		return nil, err
	}
	var all []plexFound
	for rows.Next() {
		f := plexFound{SearchHit: SearchHit{Kind: kind, InPlex: true}}
		var known sql.NullBool
		if err := rows.Scan(&f.item, &f.Title, &f.Year, &f.guid, &f.Show, &f.section, &known); err != nil {
			rows.Close()
			return nil, err
		}
		f.recorded = known.Bool
		all = append(all, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.plexHits(ctx, kind, limit, have, len(all), func(i int) (plexFound, bool, error) { return all[i], true, nil }, func(int) {})
}

// plexFound is a title in Plex with the text searched for.
type plexFound struct {
	SearchHit
	item          int64
	guid, section string
	recorded      bool
}

// plexHits picks the first of n titles found in Plex that aren't recorded
// here. at reads one, or says to pass it over; recorded hears which were.
func (s *Store) plexHits(ctx context.Context, kind string, limit int, have []SearchHit, n int,
	at func(int) (plexFound, bool, error), recorded func(int)) ([]SearchHit, error) {
	seen := map[string]bool{}
	var out []SearchHit
	for i := range n {
		if len(out) == limit || ctx.Err() != nil {
			break
		}
		f, ok, err := at(i)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if kind != "episode" && kind != "album" {
			f.Show = ""
		}
		key := strings.ToLower(f.Title)
		known := `SELECT EXISTS(SELECT 1 FROM media WHERE plex_guid=?1 AND ?1<>'')
			OR EXISTS(SELECT 1 FROM media WHERE kind='movie' AND title=?2 AND (?3=0 OR COALESCE(year,0) IN (0,?3)))`
		args := []any{f.guid, f.Title, f.Year}
		switch kind {
		case "movie":
			key += "|" + strconv.Itoa(f.Year)
		case "show":
			known, args = `SELECT EXISTS(SELECT 1 FROM media WHERE show_title=?1 AND kind='episode')`, []any{f.Title}
		case "episode":
			if f.recorded {
				continue // before its number is looked up in the whole record
			}
			if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(parent_idx,0), COALESCE(idx,0) FROM plex_items WHERE id=?`, f.item).Scan(&f.Season, &f.Episode); err != nil {
				return nil, err
			}
			f.Sub = f.Show
			key = strings.ToLower(f.Show) + "|" + strconv.Itoa(f.Season) + "|" + strconv.Itoa(f.Episode)
			known = `SELECT EXISTS(SELECT 1 FROM media WHERE plex_guid=?1 AND ?1<>'')
				OR EXISTS(SELECT 1 FROM media WHERE show_title=?2 AND season=?3 AND episode=?4 AND kind='episode')`
			args = []any{f.guid, f.Show, f.Season, f.Episode}
		case "album":
			if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(parent_title,'') FROM plex_items WHERE id=?`, f.item).Scan(&f.Sub); err != nil {
				return nil, err
			}
			f.Show = ""
			key += "|" + strings.ToLower(f.Sub)
			// An audiobook in a Plex music library is also under Books.
			known, args = `SELECT EXISTS(SELECT 1 FROM shelf_items WHERE title=?1 COLLATE NOCASE)`, []any{f.Title}
		}
		if seen[key] || slices.ContainsFunc(have, func(h SearchHit) bool {
			return kind == "show" && h.Kind == kind && strings.EqualFold(h.Title, f.Title)
		}) {
			continue
		}
		seen[key] = true
		if f.recorded {
			continue
		}
		var is bool
		if err := s.DB.QueryRowContext(ctx, known, args...).Scan(&is); err != nil {
			return nil, err
		}
		if is {
			recorded(i)
		} else {
			f.Library = f.section
			out = append(out, f.SearchHit)
		}
	}
	return out, nil
}

// bestFirst puts the exact name first, then names starting with it, then the
// most watched, and keeps limit of them.
func bestFirst(hits []SearchHit, q string, limit int) []SearchHit {
	rank := func(h SearchHit) int {
		switch t := strings.ToLower(h.Title); {
		case t == q:
			return 0
		case strings.HasPrefix(t, q):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(hits, func(a, b SearchHit) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return b.Plays - a.Plays
	})
	return hits[:min(len(hits), limit)]
}
