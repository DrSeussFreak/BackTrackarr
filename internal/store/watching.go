package store

// The watchlist and lists, check-ins ("I'm watching this now"), global
// search and the year in review read and write here.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// ---------- watchlist and lists ----------

// WatchItem is one title on the watchlist (ListID 0) or on a list.
type WatchItem struct {
	ID      int64  `json:"id"`
	ListID  int64  `json:"list_id"`
	Kind    string `json:"kind"` // movie | show
	Title   string `json:"title"`
	Year    int    `json:"year,omitempty"`
	IMDB    string `json:"imdb,omitempty"`
	TMDB    int    `json:"tmdb,omitempty"`
	TVDB    int    `json:"tvdb,omitempty"`
	Source  string `json:"source"`
	AddedAt int64  `json:"added_at"`
	// Filled in by WatchItems: the movie's page here, and how often it (or
	// the show's episodes) has been watched.
	MediaID int64 `json:"media_id,omitempty"`
	Plays   int   `json:"plays"`
}

// WatchList is one of the named lists.
type WatchList struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Source  string `json:"source"`
	Count   int    `json:"count"`
	Created int64  `json:"created_at"`
}

// ErrBadWatchItem is returned for an item with no title or an unknown kind.
var ErrBadWatchItem = errors.New("a title and a kind (movie or show) are needed")

// AddWatchItem puts a title on the watchlist or a list. Adding one that is
// already there changes nothing; adding one that was removed brings it back.
// added is false when it was already there.
func (s *Store) AddWatchItem(ctx context.Context, it WatchItem) (id int64, added bool, err error) {
	it.Title = strings.TrimSpace(it.Title)
	if it.Title == "" || (it.Kind != "movie" && it.Kind != "show") {
		return 0, false, ErrBadWatchItem
	}
	if it.Source == "" {
		it.Source = "web"
	}
	if it.AddedAt == 0 {
		it.AddedAt = time.Now().Unix()
	}
	norm := NormTitle(it.Title)
	var removed sql.NullInt64
	err = s.q(ctx).QueryRowContext(ctx, `SELECT id, removed_at FROM watch_items WHERE list_id=? AND kind=? AND norm=? AND year=?`,
		it.ListID, it.Kind, norm, it.Year).Scan(&id, &removed)
	switch {
	case err == nil && !removed.Valid:
		return id, false, nil
	case err == nil:
		_, err = s.q(ctx).ExecContext(ctx, `UPDATE watch_items SET removed_at=NULL, added_at=?, source=? WHERE id=?`, it.AddedAt, it.Source, id)
		return id, err == nil, err
	case !errors.Is(err, sql.ErrNoRows):
		return 0, false, err
	}
	res, err := s.q(ctx).ExecContext(ctx, `INSERT INTO watch_items(list_id,kind,title,norm,year,imdb,tmdb,tvdb,source,added_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		it.ListID, it.Kind, it.Title, norm, it.Year, ns(it.IMDB), ni(it.TMDB), ni(it.TVDB), it.Source, it.AddedAt)
	if err != nil {
		return 0, false, err
	}
	id, err = res.LastInsertId()
	return id, true, err
}

// RemoveWatchItem takes a title off its list. It stays known as removed, so
// an import doesn't add it back.
func (s *Store) RemoveWatchItem(ctx context.Context, id int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE watch_items SET removed_at=? WHERE id=? AND removed_at IS NULL`, time.Now().Unix(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// WatchItemID finds a title on the watchlist (or a list); 0 when it isn't on it.
func (s *Store) WatchItemID(ctx context.Context, listID int64, kind, title string, year int) int64 {
	var id int64
	_ = s.DB.QueryRowContext(ctx, `SELECT id FROM watch_items WHERE list_id=?1 AND kind=?2 AND norm=?3 AND (year=?4 OR ?4=0 OR year=0) AND removed_at IS NULL LIMIT 1`,
		listID, kind, NormTitle(title), year).Scan(&id)
	return id
}

// WatchItems lists a list's titles, newest first, with whether user ("" for
// anyone) has watched each.
func (s *Store) WatchItems(ctx context.Context, listID int64, user string) ([]WatchItem, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, list_id, kind, title, year, COALESCE(imdb,''), COALESCE(tmdb,0), COALESCE(tvdb,0), source, added_at
		FROM watch_items WHERE list_id=? AND removed_at IS NULL ORDER BY added_at DESC, id DESC`, listID)
	if err != nil {
		return nil, err
	}
	var out []WatchItem
	for rows.Next() {
		var w WatchItem
		if err := rows.Scan(&w.ID, &w.ListID, &w.Kind, &w.Title, &w.Year, &w.IMDB, &w.TMDB, &w.TVDB, &w.Source, &w.AddedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) <= fewWatchItems {
		s.fillWatchedFew(ctx, out, user)
		return out, nil
	}
	if err := s.fillWatchedAll(ctx, out, user); err != nil {
		return nil, err
	}
	return out, nil
}

// fewWatchItems is how many titles are cheaper to look up one at a time
// than by reading every movie and play.
const fewWatchItems = 300

// fillWatchedFew does what fillWatchedAll does, a title at a time, using
// indexes: a short list on a big library shouldn't read the whole history.
func (s *Store) fillWatchedFew(ctx context.Context, items []WatchItem, user string) {
	user = s.canonical(ctx, user)
	for i := range items {
		w := &items[i]
		w.MediaID, w.Plays = 0, 0
		if w.Kind == "movie" {
			if w.IMDB != "" {
				_ = s.DB.QueryRowContext(ctx, `SELECT id FROM media WHERE kind='movie' AND imdb=? ORDER BY title, year, id LIMIT 1`, w.IMDB).Scan(&w.MediaID)
			}
			if w.MediaID == 0 && w.TMDB != 0 {
				_ = s.DB.QueryRowContext(ctx, `SELECT id FROM media WHERE kind='movie' AND tmdb=? ORDER BY title, year, id LIMIT 1`, w.TMDB).Scan(&w.MediaID)
			}
			if w.MediaID == 0 {
				_ = s.DB.QueryRowContext(ctx, `SELECT id FROM media WHERE kind='movie' AND title=?1 AND (?2=0 OR COALESCE(year,0) IN (0,?2)) ORDER BY year, id LIMIT 1`,
					w.Title, w.Year).Scan(&w.MediaID)
			}
			if w.MediaID != 0 {
				_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM plays WHERE media_id=?1 AND (?2='' OR user=?2)`, w.MediaID, user).Scan(&w.Plays)
			}
			continue
		}
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM plays p WHERE p.media_id IN (
				SELECT id FROM media WHERE kind='episode' AND show_title=?1
				UNION SELECT id FROM media WHERE kind='episode' AND ?2<>0 AND show_tvdb=?2)
			AND (?3='' OR p.user=?3)`, w.Title, w.TVDB, user).Scan(&w.Plays)
	}
}

// fillWatchedAll does fillWatched for a whole list with three queries in all,
// rather than two per title: imported watchlists hold thousands of titles.
func (s *Store) fillWatchedAll(ctx context.Context, items []WatchItem, user string) error {
	if len(items) == 0 {
		return nil
	}
	user = s.canonical(ctx, user)
	type movie struct {
		id   int64
		year int
	}
	byIMDB, byTMDB, byTitle := map[string]int64{}, map[int]int64{}, map[string][]movie{}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, COALESCE(imdb,''), COALESCE(tmdb,0), title, COALESCE(year,0) FROM media WHERE kind='movie'`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var m movie
		var imdb, title string
		var tmdb int
		if err := rows.Scan(&m.id, &imdb, &tmdb, &title, &m.year); err != nil {
			rows.Close()
			return err
		}
		if imdb != "" {
			if _, ok := byIMDB[imdb]; !ok {
				byIMDB[imdb] = m.id
			}
		}
		if tmdb != 0 {
			if _, ok := byTMDB[tmdb]; !ok {
				byTMDB[tmdb] = m.id
			}
		}
		byTitle[title] = append(byTitle[title], m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	plays := map[int64]int{}
	rows, err = s.DB.QueryContext(ctx, `SELECT p.media_id, COUNT(*) FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='movie' AND (?1='' OR p.user=?1) GROUP BY p.media_id`, user)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return err
		}
		plays[id] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	type showGroup struct {
		title string
		tvdb  int
		plays int
	}
	var groups []showGroup
	byShow, byTVDB := map[string][]int{}, map[int][]int{}
	rows, err = s.DB.QueryContext(ctx, `SELECT COALESCE(m.show_title,''), COALESCE(m.show_tvdb,0), COUNT(*) FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='episode' AND (?1='' OR p.user=?1) GROUP BY 1, 2`, user)
	if err != nil {
		return err
	}
	for rows.Next() {
		var g showGroup
		if err := rows.Scan(&g.title, &g.tvdb, &g.plays); err != nil {
			rows.Close()
			return err
		}
		i := len(groups)
		groups = append(groups, g)
		byShow[g.title] = append(byShow[g.title], i)
		if g.tvdb != 0 {
			byTVDB[g.tvdb] = append(byTVDB[g.tvdb], i)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range items {
		w := &items[i]
		if w.Kind == "movie" {
			id := int64(0)
			switch {
			case w.IMDB != "" && byIMDB[w.IMDB] != 0:
				id = byIMDB[w.IMDB]
			case w.TMDB != 0 && byTMDB[w.TMDB] != 0:
				id = byTMDB[w.TMDB]
			default:
				for _, m := range byTitle[w.Title] {
					if w.Year == 0 || m.year == 0 || m.year == w.Year {
						id = m.id
						break
					}
				}
			}
			w.MediaID, w.Plays = id, plays[id]
			if id == 0 {
				w.Plays = 0
			}
			continue
		}
		// Each group of episode plays counts once, matched by name or TVDB id.
		seen := map[int]bool{}
		for _, g := range byShow[w.Title] {
			seen[g] = true
			w.Plays += groups[g].plays
		}
		if w.TVDB != 0 {
			for _, g := range byTVDB[w.TVDB] {
				if !seen[g] {
					w.Plays += groups[g].plays
				}
			}
		}
	}
	return nil
}

// fillWatched finds the movie recorded here and counts the plays.
func (s *Store) fillWatched(ctx context.Context, w *WatchItem, user string) {
	user = s.canonical(ctx, user)
	if w.Kind == "movie" {
		_ = s.DB.QueryRowContext(ctx, `SELECT id FROM media WHERE kind='movie' AND (
			(?1<>'' AND imdb=?1) OR (?2<>0 AND tmdb=?2) OR (title=?3 AND (?4=0 OR COALESCE(year,0) IN (0,?4)))) LIMIT 1`,
			w.IMDB, w.TMDB, w.Title, w.Year).Scan(&w.MediaID)
		if w.MediaID != 0 {
			_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM plays WHERE media_id=?1 AND (?2='' OR user=?2)`, w.MediaID, user).Scan(&w.Plays)
		}
		return
	}
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='episode' AND (m.show_title=?1 OR (?2<>0 AND m.show_tvdb=?2)) AND (?3='' OR p.user=?3)`, w.Title, w.TVDB, user).Scan(&w.Plays)
}

// WatchLists lists the named lists with how many titles each holds.
func (s *Store) WatchLists(ctx context.Context) ([]WatchList, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT l.id, l.name, l.source, l.created_at,
		(SELECT COUNT(*) FROM watch_items w WHERE w.list_id=l.id AND w.removed_at IS NULL)
		FROM watch_lists l ORDER BY l.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WatchList
	for rows.Next() {
		var l WatchList
		if err := rows.Scan(&l.ID, &l.Name, &l.Source, &l.Created, &l.Count); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// WatchListByID returns one list; ok is false when there is none.
func (s *Store) WatchListByID(ctx context.Context, id int64) (WatchList, bool) {
	l := WatchList{ID: id}
	err := s.DB.QueryRowContext(ctx, `SELECT name, source, created_at, (SELECT COUNT(*) FROM watch_items w WHERE w.list_id=?1 AND w.removed_at IS NULL)
		FROM watch_lists WHERE id=?1`, id).Scan(&l.Name, &l.Source, &l.Created, &l.Count)
	return l, err == nil
}

// CreateWatchList makes a list, or returns the one already called that.
func (s *Store) CreateWatchList(ctx context.Context, name, source string) (int64, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return 0, errors.New("a list needs a name")
	}
	if len(name) > 100 {
		name = name[:100]
	}
	if source == "" {
		source = "web"
	}
	var id int64
	err := s.q(ctx).QueryRowContext(ctx, `SELECT id FROM watch_lists WHERE name=? COLLATE NOCASE`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	res, err := s.q(ctx).ExecContext(ctx, `INSERT INTO watch_lists(name,source,created_at) VALUES(?,?,?)`, name, source, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteWatchList removes a list and its titles. The watchlist itself (0)
// can't be deleted.
func (s *Store) DeleteWatchList(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("the watchlist can't be deleted")
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.q(ctx).ExecContext(ctx, `DELETE FROM watch_items WHERE list_id=?`, id); err != nil {
			return err
		}
		_, err := s.q(ctx).ExecContext(ctx, `DELETE FROM watch_lists WHERE id=?`, id)
		return err
	})
}

// SyncWatchImports copies watchlist and list records kept from imports (a
// Trakt or Simkl export, MDBList, a CSV) onto the watchlist and lists. Each
// record is looked at once: one that adds nothing (a duplicate, or a title
// someone removed) is noted in watch_import_seen so it isn't read again. A
// title removed from that source's lists stays removed, and doesn't bring
// back a list that was deleted. Only one sync runs at a time.
func (s *Store) SyncWatchImports(ctx context.Context) (int, error) {
	gen := s.extrasGen.Load()
	s.watchMu.Lock()
	if s.watchSynced && s.watchGen == gen {
		s.watchMu.Unlock()
		return 0, nil
	}
	s.watchMu.Unlock()
	s.watchRun.Lock()
	defer s.watchRun.Unlock()
	rows, err := s.DB.QueryContext(ctx, `SELECT e.hash, e.source, e.kind, COALESCE(e.title,''), e.raw, e.imported_at FROM import_extras e
		WHERE e.kind IN ('watchlist','list') AND NOT EXISTS (SELECT 1 FROM watch_items w WHERE w.ext_hash=e.hash)
		AND NOT EXISTS (SELECT 1 FROM watch_import_seen d WHERE d.hash=e.hash)`)
	if err != nil {
		return 0, err
	}
	type rec struct {
		hash, source, kind, title string
		raw                       []byte
		at                        int64
	}
	var recs []rec
	for rows.Next() {
		var r rec
		if err := rows.Scan(&r.hash, &r.source, &r.kind, &r.title, &r.raw, &r.at); err != nil {
			rows.Close()
			return 0, err
		}
		recs = append(recs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	added := 0
	seen := func(ctx context.Context, hash string) error {
		_, err := s.q(ctx).ExecContext(ctx, `INSERT OR IGNORE INTO watch_import_seen(hash) VALUES(?)`, hash)
		return err
	}
	// In batches, each its own write: a big import never holds the write
	// lock for long, and what's done is kept if a later batch fails.
	const batch = 500
	for from := 0; from < len(recs); from += batch {
		part := recs[from:min(from+batch, len(recs))]
		n := 0
		err := s.InTx(ctx, func(ctx context.Context) error {
			for _, r := range part {
				raw, _ := unpack(r.raw)
				it, list, ok := ParseWatchRecord(r.title, raw)
				if !ok {
					if err := seen(ctx, r.hash); err != nil {
						return err
					}
					continue
				}
				it.Source, it.AddedAt = strings.TrimSuffix(r.source, "-import"), r.at
				norm := NormTitle(it.Title)
				if r.kind == "list" {
					if list == "" {
						list = "Imported list"
					}
					// A list that was deleted after someone took its titles off
					// doesn't come back for a leftover record of one of them.
					var have, gone int
					_ = s.q(ctx).QueryRowContext(ctx, `SELECT 1 FROM watch_lists WHERE name=? COLLATE NOCASE`, strings.Join(strings.Fields(list), " ")).Scan(&have)
					if have == 0 {
						_ = s.q(ctx).QueryRowContext(ctx, `SELECT 1 FROM watch_items WHERE source=?1 AND kind=?2 AND norm=?3 AND year=?4 AND removed_at IS NOT NULL LIMIT 1`,
							it.Source, it.Kind, norm, it.Year).Scan(&gone)
					}
					if gone == 1 {
						if err := seen(ctx, r.hash); err != nil {
							return err
						}
						continue
					}
					id, err := s.CreateWatchList(ctx, list, it.Source)
					if err != nil {
						return err
					}
					it.ListID = id
				}
				// Known already (added by hand, or from another import): only note
				// the record, so it isn't looked at again.
				res, err := s.q(ctx).ExecContext(ctx, `UPDATE watch_items SET ext_hash=?1 WHERE list_id=?2 AND kind=?3 AND norm=?4 AND year=?5 AND ext_hash IS NULL`,
					r.hash, it.ListID, it.Kind, norm, it.Year)
				if err != nil {
					return err
				}
				if c, _ := res.RowsAffected(); c > 0 {
					continue
				}
				res, err = s.q(ctx).ExecContext(ctx, `INSERT OR IGNORE INTO watch_items(list_id,kind,title,norm,year,imdb,tmdb,tvdb,source,ext_hash,added_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
					it.ListID, it.Kind, it.Title, norm, it.Year, ns(it.IMDB), ni(it.TMDB), ni(it.TVDB), it.Source, r.hash, it.AddedAt)
				if err != nil {
					return err
				}
				if c, _ := res.RowsAffected(); c > 0 {
					n++
				} else if err := seen(ctx, r.hash); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return added, err
		}
		added += n
	}
	s.watchMu.Lock()
	s.watchSynced, s.watchGen = true, gen
	s.watchMu.Unlock()
	return added, nil
}

// ParseWatchRecord reads one kept watchlist or list record: a Trakt or Simkl
// item ({"movie": {...}} or {"show": {...}}), an MDBList item (optionally
// wrapped as {"list": name, "item": {...}}) or a CSV row. fallback is the
// title the import noted, used when the record has none.
func ParseWatchRecord(fallback string, raw []byte) (WatchItem, string, bool) {
	var el map[string]any
	if err := json.Unmarshal(raw, &el); err != nil {
		el = map[string]any{}
	}
	list := ""
	if l, ok := el["list"].(string); ok {
		if inner, ok := el["item"].(map[string]any); ok {
			list, el = l, inner
		}
	}
	it := WatchItem{Kind: "movie"}
	found := false
	for _, k := range []string{"movie", "show", "anime"} {
		obj, ok := el[k].(map[string]any)
		if !ok {
			continue
		}
		if k != "movie" {
			it.Kind = "show"
		}
		it.Title, it.Year = wStr(obj, "title"), wInt(obj, "year")
		wIDs(&it, obj)
		found = it.Title != ""
		break
	}
	if !found {
		it.Title = wStr(el, "title", "Title", "Name", "name", "Movie", "Film")
		it.Year = wInt(el, "year", "Year", "release_year", "Release Year")
		wIDs(&it, el)
		if it.IMDB == "" {
			if c := wStr(el, "imdb_id", "Const", "IMDb ID", "imdb"); strings.HasPrefix(c, "tt") {
				it.IMDB = c
			}
		}
		t := strings.ToLower(wStr(el, "mediatype", "type", "Title Type", "Type", "media_type"))
		if strings.Contains(t, "show") || strings.Contains(t, "tv") || strings.Contains(t, "series") || t == "episode" || t == "anime" {
			it.Kind = "show"
		}
	}
	if it.Title == "" {
		it.Title = strings.TrimSpace(fallback)
		// "Heat (1995)", as the import noted it.
		if i := strings.LastIndex(it.Title, " ("); i > 0 && strings.HasSuffix(it.Title, ")") && it.Year == 0 {
			if y, err := strconv.Atoi(it.Title[i+2 : len(it.Title)-1]); err == nil && y > 1800 && y < 3000 {
				it.Title, it.Year = it.Title[:i], y
			}
		}
	}
	return it, list, it.Title != ""
}

func wIDs(it *WatchItem, obj map[string]any) {
	ids, _ := obj["ids"].(map[string]any)
	if ids == nil {
		return
	}
	if v := wStr(ids, "imdb"); strings.HasPrefix(v, "tt") {
		it.IMDB = v
	}
	it.TMDB, it.TVDB = wInt(ids, "tmdb"), wInt(ids, "tvdb")
}

func wStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

func wInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return int(v)
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return n
			}
		}
	}
	return 0
}

// ---------- check-ins ----------

// Checkin is "I'm watching this now".
type Checkin struct {
	ID        int64       `json:"id"`
	MediaID   int64       `json:"media_id"`
	User      string      `json:"user"`
	StartedAt int64       `json:"started_at"`
	EndsAt    int64       `json:"ends_at"`
	State     string      `json:"state"`
	Media     model.Media `json:"media"`
}

const checkinCols = `c.id, c.media_id, c.user, c.started_at, c.ends_at, c.state, ` + mediaCols

func scanCheckins(rows *sql.Rows) ([]Checkin, error) {
	defer rows.Close()
	var out []Checkin
	for rows.Next() {
		var c Checkin
		if err := rows.Scan(append([]any{&c.ID, &c.MediaID, &c.User, &c.StartedAt, &c.EndsAt, &c.State}, mediaDest(&c.Media)...)...); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddCheckin opens a check-in. Closing any other open one is the caller's.
func (s *Store) AddCheckin(ctx context.Context, mediaID int64, user string, start, end time.Time) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO checkins(media_id,user,started_at,ends_at,state) VALUES(?,?,?,?,'watching')`,
		mediaID, s.canonical(ctx, user), start.Unix(), end.Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// OpenCheckins lists check-ins still open, for one person ("" for everyone).
func (s *Store) OpenCheckins(ctx context.Context, user string) ([]Checkin, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+checkinCols+` FROM checkins c JOIN media m ON m.id=c.media_id
		WHERE c.state='watching' AND (?1='' OR c.user=?1) ORDER BY c.started_at DESC`, s.canonical(ctx, user))
	if err != nil {
		return nil, err
	}
	return scanCheckins(rows)
}

// DueCheckins lists open check-ins whose running time has passed.
func (s *Store) DueCheckins(ctx context.Context, now time.Time) ([]Checkin, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+checkinCols+` FROM checkins c JOIN media m ON m.id=c.media_id
		WHERE c.state='watching' AND c.ends_at<=? ORDER BY c.ends_at`, now.Unix())
	if err != nil {
		return nil, err
	}
	return scanCheckins(rows)
}

// GetCheckin returns one check-in.
func (s *Store) GetCheckin(ctx context.Context, id int64) (*Checkin, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+checkinCols+` FROM checkins c JOIN media m ON m.id=c.media_id WHERE c.id=?`, id)
	if err != nil {
		return nil, err
	}
	out, err := scanCheckins(rows)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

// CloseCheckin marks an open check-in done or cancelled. ok is false when it
// was already closed, so it is only ever closed once.
func (s *Store) CloseCheckin(ctx context.Context, id int64, state string) (bool, error) {
	if state != "done" && state != "cancelled" {
		return false, fmt.Errorf("unknown check-in state %q", state)
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE checkins SET state=? WHERE id=? AND state='watching'`, state, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ---------- search ----------

// SearchHit is one result of the global search.
type SearchHit struct {
	Kind    string `json:"kind"` // movie | show | episode | book | audiobook | game
	Title   string `json:"title"`
	Year    int    `json:"year,omitempty"`
	Sub     string `json:"sub,omitempty"` // the show of an episode, a book's author
	ID      int64  `json:"id,omitempty"`  // media id, or shelf item id
	Show    string `json:"show,omitempty"`
	Season  int    `json:"season,omitempty"`
	Episode int    `json:"episode,omitempty"`
	Plays   int    `json:"plays"`
}

func likeArg(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// Search finds movies, shows, episodes and books or games whose title holds
// q, best matches first (titles starting with it, then the most watched).
// Each group has at most limit hits.
func (s *Store) Search(ctx context.Context, q string, limit int) ([]SearchHit, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 8
	}
	like, prefix := likeArg(q), strings.ToLower(q)
	var out []SearchHit
	add := func(query string, scan func(*sql.Rows) (SearchHit, error), args ...any) error {
		rows, err := s.DB.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			h, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, h)
		}
		return rows.Err()
	}
	err := add(`SELECT m.id, m.title, COALESCE(m.year,0), (SELECT COUNT(*) FROM plays p WHERE p.media_id=m.id) n
		FROM media m WHERE m.kind='movie' AND m.title LIKE ?1 ESCAPE '\'
		ORDER BY substr(lower(m.title),1,length(?2))=?2 DESC, n DESC, m.title LIMIT ?3`, func(r *sql.Rows) (SearchHit, error) {
		h := SearchHit{Kind: "movie"}
		return h, r.Scan(&h.ID, &h.Title, &h.Year, &h.Plays)
	}, like, prefix, limit)
	if err != nil {
		return nil, err
	}
	err = add(`SELECT m.show_title, COUNT(p.id) n FROM media m LEFT JOIN plays p ON p.media_id=m.id
		WHERE m.kind='episode' AND m.show_title LIKE ?1 ESCAPE '\' GROUP BY m.show_title
		ORDER BY substr(lower(m.show_title),1,length(?2))=?2 DESC, n DESC, m.show_title LIMIT ?3`, func(r *sql.Rows) (SearchHit, error) {
		h := SearchHit{Kind: "show"}
		return h, r.Scan(&h.Title, &h.Plays)
	}, like, prefix, limit)
	if err != nil {
		return nil, err
	}
	err = add(`SELECT m.id, m.title, COALESCE(m.show_title,''), COALESCE(m.season,0), COALESCE(m.episode,0) FROM media m
		WHERE m.kind='episode' AND m.title LIKE ?1 ESCAPE '\' AND length(?2) >= 3
		ORDER BY substr(lower(m.title),1,length(?2))=?2 DESC, m.show_title, m.season, m.episode LIMIT ?3`, func(r *sql.Rows) (SearchHit, error) {
		h := SearchHit{Kind: "episode"}
		err := r.Scan(&h.ID, &h.Title, &h.Show, &h.Season, &h.Episode)
		h.Sub = h.Show
		return h, err
	}, like, prefix, limit)
	if err != nil {
		return nil, err
	}
	err = add(`SELECT id, media_type, title, COALESCE(creator,''), COALESCE(year,0) FROM shelf_items
		WHERE title LIKE ?1 ESCAPE '\' ORDER BY substr(lower(title),1,length(?2))=?2 DESC, COALESCE(last_activity,0) DESC LIMIT ?3`, func(r *sql.Rows) (SearchHit, error) {
		var h SearchHit
		return h, r.Scan(&h.ID, &h.Kind, &h.Title, &h.Sub, &h.Year)
	}, like, prefix, limit)
	return out, err
}

// ---------- year in review ----------

// YearPlay is one movie or episode play, for the year in review.
type YearPlay struct {
	At        int64
	MediaID   int64
	Kind      string
	Title     string
	Show      string
	Year      int
	DurationS int
}

// PlaysBetween lists movie and episode plays from from up to (not
// including) to, oldest first, for one person ("" for everyone). Private
// plays count: this is only shown here.
func (s *Store) PlaysBetween(ctx context.Context, from, to time.Time, user string) ([]YearPlay, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT p.watched_at, m.id, m.kind, m.title, COALESCE(m.show_title,''), COALESCE(m.year,0), COALESCE(m.duration_s,0)
		FROM plays p JOIN media m ON m.id=p.media_id
		WHERE p.watched_at >= ?1 AND p.watched_at < ?2 AND m.kind IN ('movie','episode') AND (?3='' OR p.user=?3)
		ORDER BY p.watched_at`, from.Unix(), to.Unix(), s.canonical(ctx, user))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []YearPlay
	for rows.Next() {
		var p YearPlay
		if err := rows.Scan(&p.At, &p.MediaID, &p.Kind, &p.Title, &p.Show, &p.Year, &p.DurationS); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PlayYearRange is the first and last calendar years with a movie or
// episode play (0, 0 with none).
func (s *Store) PlayYearRange(ctx context.Context) (int, int) {
	var lo, hi sql.NullInt64
	_ = s.DB.QueryRowContext(ctx, `SELECT MIN(watched_at), MAX(watched_at) FROM plays WHERE watched_at > 0`).Scan(&lo, &hi)
	if !lo.Valid {
		return 0, 0
	}
	return time.Unix(lo.Int64, 0).Year(), time.Unix(hi.Int64, 0).Year()
}

// MediaPrivate reports whether an item was played from a private library,
// so what is done to it here is never sent to other services.
func (s *Store) MediaPrivate(ctx context.Context, mediaID int64) bool {
	var one int
	return s.DB.QueryRowContext(ctx, `SELECT 1 FROM plays WHERE media_id=? AND private=1 LIMIT 1`, mediaID).Scan(&one) == nil
}
