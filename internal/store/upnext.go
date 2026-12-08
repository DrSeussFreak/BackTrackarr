package store

import (
	"context"
	"encoding/json"
	"strings"
)

// What the dashboard's "Continue watching" is built from: the shows someone
// has been watching, which of their episodes are in Plex, and which movies in
// Radarr belong to the same series.

// ShowSeen is a show someone watched, and when they last did.
type ShowSeen struct {
	Title string
	Last  int64
}

// userIs is the test for one person's plays, or everyone's when user is "".
func userIs(user string, args []any) (string, []any) {
	if user == "" {
		return ``, args
	}
	return ` AND p.user = ?`, append(args, user)
}

// forUser is userIs for queries that take the person as ?1. They are written
// with (?1=” OR p.user=?1), which SQLite can't answer from an index, so
// every play gets read even for one person. This swaps in p.user=?1 for one
// person and a test that is simply true for everyone (?1 stays in use, so
// the arguments don't change).
func forUser(q, user string) string {
	for _, col := range []string{"p.user", "r.user"} {
		test := "?1=''"
		if user != "" {
			test = col + "=?1"
		}
		q = strings.ReplaceAll(q, "(?1='' OR "+col+"=?1)", test)
	}
	return q
}

// RecentShows lists the shows watched since a time, most recent first.
func (s *Store) RecentShows(ctx context.Context, user string, since int64, limit int) ([]ShowSeen, error) {
	who, args := userIs(user, []any{since})
	rows, err := s.DB.QueryContext(ctx, `SELECT m.show_title, MAX(p.watched_at) FROM plays p JOIN media m ON m.id = p.media_id
		WHERE p.watched_at >= ?`+who+` AND m.kind = 'episode' AND m.show_title IS NOT NULL AND m.show_title <> ''
		GROUP BY m.show_title ORDER BY 2 DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShowSeen
	for rows.Next() {
		var x ShowSeen
		if err := rows.Scan(&x.Title, &x.Last); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// WatchedEpisodes is the set of a show's episodes someone has watched, as
// {season, episode}.
func (s *Store) WatchedEpisodes(ctx context.Context, user, show string) (map[[2]int]bool, error) {
	who, args := userIs(user, []any{show})
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT m.season, m.episode FROM media m JOIN plays p ON p.media_id = m.id
		WHERE m.show_title = ? AND m.kind = 'episode' AND m.season IS NOT NULL AND m.episode IS NOT NULL`+who, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]int]bool{}
	for rows.Next() {
		var se, ep int
		if err := rows.Scan(&se, &ep); err != nil {
			return nil, err
		}
		out[[2]int{se, ep}] = true
	}
	return out, rows.Err()
}

// EpisodeRef is one episode Plex has, by its place in the show.
type EpisodeRef struct {
	Season, Episode int
	Title           string
	Added           int64
}

// PlexEpisodesOf lists the episodes of a show that are in Plex now, in order,
// without specials. An episode that is in more than one library is listed once.
func (s *Store) PlexEpisodesOf(ctx context.Context, show string) ([]EpisodeRef, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT parent_idx, idx, COALESCE(title,''), COALESCE(added_at,0) FROM plex_items
		WHERE type = 'episode' AND grandparent_title = ? AND parent_idx > 0 AND idx IS NOT NULL AND deleted_at IS NULL
		ORDER BY parent_idx, idx`, show)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EpisodeRef
	for rows.Next() {
		var e EpisodeRef
		if err := rows.Scan(&e.Season, &e.Episode, &e.Title, &e.Added); err != nil {
			return nil, err
		}
		if n := len(out); n > 0 && out[n-1].Season == e.Season && out[n-1].Episode == e.Episode {
			continue
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ArrMovie is a movie in Radarr with the series it belongs to, if any.
type ArrMovie struct {
	Instance   string
	Title      string
	Year, TMDB int
	HasFile    bool
	SeriesID   int    // TMDB collection id, 0 if it stands alone
	Series     string // the collection's name
}

// RadarrMovies reads every movie in Radarr. It opens each one's stored
// record, so callers keep the answer rather than asking on every page.
func (s *Store) RadarrMovies(ctx context.Context) ([]ArrMovie, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT instance, COALESCE(title,''), COALESCE(year,0), COALESCE(tmdb,0), data FROM arr_items
		WHERE kind = 'movie' AND deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArrMovie
	for rows.Next() {
		var m ArrMovie
		var data []byte
		if err := rows.Scan(&m.Instance, &m.Title, &m.Year, &m.TMDB, &data); err != nil {
			return nil, err
		}
		if raw, err := unpack(data); err == nil {
			var d struct {
				HasFile    bool `json:"hasFile"`
				Collection struct {
					ID    int    `json:"tmdbId"`
					Title string `json:"title"`
					Name  string `json:"name"` // older Radarr
				} `json:"collection"`
			}
			if json.Unmarshal(raw, &d) == nil {
				m.HasFile, m.SeriesID, m.Series = d.HasFile, d.Collection.ID, d.Collection.Title
				if m.Series == "" {
					m.Series = d.Collection.Name
				}
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MovieWatchedAt is when someone last watched the movie with this TMDB id,
// or 0 if they haven't.
func (s *Store) MovieWatchedAt(ctx context.Context, user string, tmdb int) int64 {
	if tmdb == 0 {
		return 0
	}
	who, args := userIs(user, []any{tmdb})
	var at int64
	_ = s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(p.watched_at),0) FROM media m JOIN plays p ON p.media_id = m.id
		WHERE m.kind = 'movie' AND m.tmdb = ?`+who, args...).Scan(&at)
	return at
}
