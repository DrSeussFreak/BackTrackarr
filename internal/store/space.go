package store

import (
	"context"
	"strings"
)

// Space is how much of the database one kind of data takes.
type Space struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// spaceNames says in plain words what each table holds. A table that isn't
// named here counts as everything else.
var spaceNames = map[string]string{
	"media": "Watch history", "plays": "Watch history", "ratings": "Watch history", "sessions": "Watch history", "removed_plays": "Watch history", "plex_streams": "Watch history",
	"plex_items": "Plex titles", "plex_show_lists": "Plex titles",
	"plex_lists": "Plex playlists and collections", "plex_list_items": "Plex playlists and collections",
	"plex_versions": "Earlier copies of Plex titles and playlists",
	"arr_items":     "Sonarr and Radarr titles", "arr_config": "Sonarr and Radarr titles",
	"shelf_items": "Books and games", "shelf_events": "Books and games", "comics": "Books and games", "comic_reads": "Books and games",
	"import_extras": "Records kept from imports",
	"rec_runs":      "For you", "rec_ignores": "For you", "recs": "For you",
}

const (
	spaceOther = "Everything else"
	spaceIndex = "Indexes, which make pages fast"
	spaceEmpty = "Empty, ready for new data"
)

// SpaceUsed adds up what each kind of data takes, in no order. This build of SQLite can't say how big a table is, so the lengths
// of what is in it are added up, which opens no large record. What is left of
// the file is its indexes. It goes through every table: for the nightly
// check, not for a page.
func (s *Store) SpaceUsed(ctx context.Context) ([]Space, error) {
	tables, err := s.strings(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	sum := map[string]int64{}
	var data int64
	for _, t := range tables {
		cols, err := s.strings(ctx, `SELECT name FROM pragma_table_info(?)`, t)
		if err != nil {
			return nil, err
		}
		quote := func(n string) string { return `"` + strings.ReplaceAll(n, `"`, `""`) + `"` }
		row := []string{"6"} // a row's own bookkeeping
		for _, c := range cols {
			c = quote(c)
			row = append(row, `CASE typeof(`+c+`) WHEN 'null' THEN 1 WHEN 'integer' THEN 4 WHEN 'real' THEN 9 ELSE octet_length(`+c+`)+2 END`)
		}
		var n int64
		if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(`+strings.Join(row, "+")+`),0) FROM `+quote(t)).Scan(&n); err != nil {
			return nil, err
		}
		name := spaceNames[t]
		if name == "" {
			name = spaceOther
		}
		sum[name] += n
		data += n
	}
	st, err := s.DBStats(ctx)
	if err != nil {
		return nil, err
	}
	// Pages, not the file's size: the newest may still be in the write log.
	var pages int64
	if err := s.DB.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return nil, err
	}
	sum[spaceEmpty] = st.Wasted()
	sum[spaceIndex] = max(pages*st.PageSize-st.Wasted()-data, 0)
	var out []Space
	for n, b := range sum {
		out = append(out, Space{n, b})
	}
	return out, nil
}
