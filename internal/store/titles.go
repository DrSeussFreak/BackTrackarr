package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Pages for one show, season, episode or movie read from here. A show is
// known by its title, the same way plays name it.

// EpisodePlays is one episode that has been recorded, with its plays for a
// person ("" for everyone).
type EpisodePlays struct {
	MediaID int64
	Season  int
	Episode int
	Title   string
	IDs     model.IDs // TMDB and TVDB
	Plays   int
	First   int64
	Last    int64
}

// ShowEpisodes lists the episodes of a show that are in the database.
//
// Only specials come with their ids. Reading those means opening an episode's
// whole record; all the rest is in the indexes. For a show with 800 watched
// episodes that alone took seconds on a slow disk.
//
// The last few shows are kept until something is played or changed, so going
// from season to season doesn't read them again.
func (s *Store) ShowEpisodes(ctx context.Context, show, user string) ([]EpisodePlays, error) {
	key := fmt.Sprintf("%d|%s|%s", s.gen.Load(), user, show)
	k := &s.keptShows
	k.mu.Lock()
	i := slices.IndexFunc(k.shows, func(o keptShow) bool { return o.key == key && time.Since(o.at) < yearKept })
	if i >= 0 {
		defer k.mu.Unlock()
		return slices.Clone(k.shows[i].eps), nil
	}
	k.mu.Unlock()
	eps, err := s.showEpisodes(ctx, show, user)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.shows) >= 5 {
		k.shows = slices.Delete(k.shows, 0, 1)
	}
	k.shows = append(k.shows, keptShow{key, time.Now(), slices.Clone(eps)})
	return eps, nil
}

type keptShow struct {
	key string
	at  time.Time
	eps []EpisodePlays
}

type keptShows struct {
	mu    sync.Mutex
	shows []keptShow // the oldest first
}

const showEpisodesSQL = `SELECT m.id, COALESCE(m.season,0), COALESCE(m.episode,0), m.title,
	COUNT(p.id), COALESCE(MIN(p.watched_at),0), COALESCE(MAX(p.watched_at),0)
	FROM media m INDEXED BY media_episodes LEFT JOIN plays p ON p.media_id=m.id AND (?2='' OR p.user=?2)
	WHERE m.kind='episode' AND m.show_title=?1
	GROUP BY m.id ORDER BY 2, 3, m.id`

func (s *Store) showEpisodes(ctx context.Context, show, user string) ([]EpisodePlays, error) {
	rows, err := s.DB.QueryContext(ctx, showEpisodesSQL, show, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EpisodePlays
	for rows.Next() {
		var e EpisodePlays
		if err := rows.Scan(&e.MediaID, &e.Season, &e.Episode, &e.Title, &e.Plays, &e.First, &e.Last); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range out {
		if e := &out[i]; e.Season == 0 {
			err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(tmdb,0), COALESCE(tvdb,0) FROM media WHERE id=?`, e.MediaID).Scan(&e.IDs.TMDB, &e.IDs.TVDB)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
	}
	return out, nil
}

// ShowExists reports whether any episode of a show is recorded or archived.
func (s *Store) ShowExists(ctx context.Context, show string) bool {
	var n int
	_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM media WHERE kind='episode' AND show_title=?1)
		OR EXISTS(SELECT 1 FROM plex_items WHERE type='show' AND title=?1 AND deleted_at IS NULL)`, show).Scan(&n)
	return n != 0
}

// MediaPlays returns every play of one item, newest first.
func (s *Store) MediaPlays(ctx context.Context, mediaID int64, user string) ([]PlayRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+playCols+` FROM plays p JOIN media m ON m.id=p.media_id
		WHERE p.media_id=?1 AND (?2='' OR p.user=?2) ORDER BY p.watched_at DESC, p.id DESC LIMIT 500`, mediaID, user)
	if err != nil {
		return nil, err
	}
	return scanPlays(rows)
}

// HasPlay reports whether a person has any play of an item.
func (s *Store) HasPlay(ctx context.Context, mediaID int64, user string) bool {
	var n int
	_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM plays WHERE media_id=? AND user=?)`, mediaID, user).Scan(&n)
	return n != 0
}

// UserRating is one person's rating of an item.
type UserRating struct {
	User   string
	Rating float64
	At     int64
	Source string
}

func (s *Store) MediaRatings(ctx context.Context, mediaID int64) ([]UserRating, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT user, rating, rated_at, COALESCE(source,'') FROM ratings WHERE media_id=? ORDER BY rated_at DESC`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserRating
	for rows.Next() {
		var r UserRating
		if err := rows.Scan(&r.User, &r.Rating, &r.At, &r.Source); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ShowRatings averages each person's episode ratings for a show.
func (s *Store) ShowRatings(ctx context.Context, show string) ([]UserRating, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.user, AVG(r.rating), MAX(r.rated_at) FROM ratings r JOIN media m ON m.id=r.media_id
		WHERE m.kind='episode' AND m.show_title=? GROUP BY r.user ORDER BY r.user`, show)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserRating
	for rows.Next() {
		var r UserRating
		if err := rows.Scan(&r.User, &r.Rating, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FindMovie returns a recorded movie by title and (when not 0) year.
//
// The name as written is looked up first, from the index. Services write the
// same name with other capitals ("THE FURTHER MIS-ADVENTURES OF CLIFF BOOTH"
// in Radarr), so only when that finds nothing are capitals ignored.
func (s *Store) FindMovie(ctx context.Context, title string, year int) (model.Media, bool) {
	const q = `SELECT id FROM media WHERE kind='movie' AND title=?1%s AND (?2=0 OR COALESCE(year,0) IN (0,?2))
		ORDER BY COALESCE(year,0)=?2 DESC, id LIMIT 1`
	var id int64
	err := s.DB.QueryRowContext(ctx, fmt.Sprintf(q, ""), title, year).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.DB.QueryRowContext(ctx, fmt.Sprintf(q, " COLLATE NOCASE"), title, year).Scan(&id)
	}
	if err != nil {
		return model.Media{}, false
	}
	m, err := s.GetMedia(ctx, id)
	return m, err == nil
}

// PlexEntry is one item from the archived Plex library.
type PlexEntry struct {
	RatingKey string
	ServerID  string // the Plex server's machine identifier
	ParentKey string // an episode's season
	Section   string
	Title     string
	Year      int
	Season    int
	Episode   int
	Released  string // YYYY-MM-DD, when Plex knows it
	Raw       []byte // Plex's own description of the item, as JSON; not all of it from PlexEpisodes
}

func (s *Store) plexEntries(ctx context.Context, where string, args ...any) ([]PlexEntry, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT rating_key, COALESCE(section_title,''), COALESCE(title,''), COALESCE(year,0),
		COALESCE(parent_idx,0), COALESCE(idx,0), server_id, COALESCE(parent_key,''), data FROM plex_items WHERE deleted_at IS NULL AND `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlexEntry
	for rows.Next() {
		var p PlexEntry
		var data []byte
		if err := rows.Scan(&p.RatingKey, &p.Section, &p.Title, &p.Year, &p.Season, &p.Episode, &p.ServerID, &p.ParentKey, &data); err != nil {
			return nil, err
		}
		if raw, err := unpack(data); err == nil {
			p.Raw = raw
			var d struct {
				Released string `json:"originallyAvailableAt"`
			}
			if json.Unmarshal(raw, &d) == nil {
				p.Released = d.Released
			}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PlexShows returns the archived Plex shows with this title (one per library).
func (s *Store) PlexShows(ctx context.Context, show string) ([]PlexEntry, error) {
	return s.plexEntries(ctx, `type='show' AND title=? ORDER BY id`, show)
}

// PlexEpisodes returns a show's archived episodes, in order. They come without
// Plex's own description (see PlexRecord); a special has only its ids there.
func (s *Store) PlexEpisodes(ctx context.Context, show string) ([]PlexEntry, error) {
	page, _ := ctx.Value(pageEpisodesKey{}).(*pageEpisodes)
	if page != nil {
		page.mu.Lock()
		defer page.mu.Unlock()
		if eps := page.shows[show]; len(eps) > 0 {
			return slices.Clone(eps), nil
		}
	}
	eps, err := s.showList(ctx, show)
	if page != nil && err == nil {
		page.shows[show] = eps // none is asked again: Plex may be looked in first
		return slices.Clone(eps), nil
	}
	return eps, err
}

// pageEpisodes keeps the Plex episodes read for one page. Each carries its
// whole Plex record, and a show's page asks for them several times: with 400
// episodes that took over a second.
type pageEpisodes struct {
	mu    sync.Mutex
	shows map[string][]PlexEntry
}

type pageEpisodesKey struct{}

// ReadEpisodesOnce returns a context, for building one page, in which each
// show's Plex episodes are read only once.
func ReadEpisodesOnce(ctx context.Context) context.Context {
	return context.WithValue(ctx, pageEpisodesKey{}, &pageEpisodes{shows: map[string][]PlexEntry{}})
}

// MovieByTMDB finds a recorded movie by its TMDB number.
func (s *Store) MovieByTMDB(ctx context.Context, tmdb int) (model.Media, bool) {
	var id int64
	if tmdb == 0 || s.DB.QueryRowContext(ctx, `SELECT id FROM media WHERE kind='movie' AND tmdb=? ORDER BY id LIMIT 1`, tmdb).Scan(&id) != nil {
		return model.Media{}, false
	}
	m, err := s.GetMedia(ctx, id)
	return m, err == nil
}

// PlexMovies returns archived Plex movies matching a title and year; when the
// name as written finds none, capitals are ignored (see FindMovie). The inner
// SELECT is answered from an index, without opening the items.
func (s *Store) PlexMovies(ctx context.Context, title string, year int) ([]PlexEntry, error) {
	l, err := s.plexEntries(ctx, `type='movie' AND title=?1 AND (?2=0 OR COALESCE(year,0) IN (0,?2)) ORDER BY id`, title, year)
	if err != nil || len(l) > 0 {
		return l, err
	}
	return s.plexEntries(ctx, `id IN (SELECT id FROM plex_items WHERE deleted_at IS NULL AND type='movie' AND title=?1 COLLATE NOCASE
		AND (?2=0 OR COALESCE(year,0) IN (0,?2))) ORDER BY id`, title, year)
}

// ArrRecord is a series or movie as a Sonarr/Radarr instance last reported it.
type ArrRecord struct {
	Instance  string
	ArrID     int64
	Title     string
	TVDB      int
	TMDB      int
	IMDB      string
	Monitored bool
	Raw       []byte
}

// ArrFind finds a title in Sonarr ("series") or Radarr ("movie") by any of
// its ids, or else by its exact name and year.
func (s *Store) ArrFind(ctx context.Context, kind, title string, year, tvdb, tmdb int, imdb string) ([]ArrRecord, error) {
	// One lookup per id the title has, each answered from its own index, and
	// the name last. A single WHERE with ORs between them read every row,
	// whole Sonarr and Radarr records included. Ids rank before the name, so
	// an instance's id match wins over a same-named title.
	const cols = `SELECT instance, arr_id, COALESCE(title,''), COALESCE(tvdb,0), COALESCE(tmdb,0),
		COALESCE(imdb,''), COALESCE(monitored,0), data, `
	const live = ` AND kind=? AND deleted_at IS NULL`
	var parts []string
	var args []any
	if tvdb != 0 {
		parts = append(parts, cols+`1 FROM arr_items WHERE tvdb=?`+live)
		args = append(args, tvdb, kind)
	}
	if tmdb != 0 {
		parts = append(parts, cols+`2 FROM arr_items WHERE tmdb=?`+live)
		args = append(args, tmdb, kind)
	}
	if imdb != "" {
		parts = append(parts, cols+`3 FROM arr_items WHERE imdb=?`+live)
		args = append(args, imdb, kind)
	}
	if title != "" {
		parts = append(parts, cols+`4 FROM arr_items WHERE title=? COLLATE NOCASE`+live+` AND (?=0 OR COALESCE(year,0) IN (0,?))`)
		args = append(args, title, kind, year, year)
	}
	if len(parts) == 0 {
		return nil, nil
	}
	// The last column is the rank; ORDER BY names it by position.
	rows, err := s.DB.QueryContext(ctx, strings.Join(parts, " UNION ALL ")+` ORDER BY 1, 9`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArrRecord
	seen := map[string]bool{}
	for rows.Next() {
		var r ArrRecord
		var data []byte
		var rank int
		if err := rows.Scan(&r.Instance, &r.ArrID, &r.Title, &r.TVDB, &r.TMDB, &r.IMDB, &r.Monitored, &data, &rank); err != nil {
			return nil, err
		}
		if seen[r.Instance] {
			continue // one per instance
		}
		seen[r.Instance] = true
		if raw, err := unpack(data); err == nil {
			r.Raw = raw
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
