package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// NowPlayingRow is one playback in progress.
type NowPlayingRow struct {
	Key       string      `json:"key"`
	User      string      `json:"user"`
	State     string      `json:"state"`
	Progress  float64     `json:"progress"`
	UpdatedAt int64       `json:"updated_at"`
	Player    string      `json:"player,omitempty"`
	Product   string      `json:"product,omitempty"` // the player app, e.g. "Plezy"
	Source    string      `json:"source,omitempty"`
	Media     model.Media `json:"media"`
	Display   string      `json:"display"`
	Counted   bool        `json:"counted"`
	FinishAt  float64     `json:"finish_at"`
	// CanStop: End session can stop the real stream, not just clear this row.
	CanStop bool `json:"can_stop"`
}

// NowPlaying lists current sessions. A source can vanish without saying it
// stopped, so sessions that have gone quiet for too long are left out.
func (s *Store) NowPlaying(ctx context.Context) ([]NowPlayingRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT s.key, s.user, s.state, s.progress, s.updated_at, COALESCE(s.player,''), COALESCE(s.product,''), COALESCE(s.source,''), s.scrobbled, `+mediaCols+`
		FROM sessions s JOIN media m ON m.id=s.media_id WHERE s.state IN (?,?,?) AND COALESCE(s.source,'')<>'plex-mark' ORDER BY s.updated_at DESC LIMIT 50`,
		model.ActStart, model.ActPause, model.ActWatched)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().Unix()
	out := []NowPlayingRow{}
	for rows.Next() {
		var r NowPlayingRow
		dest := append([]any{&r.Key, &r.User, &r.State, &r.Progress, &r.UpdatedAt, &r.Player, &r.Product, &r.Source, &r.Counted}, mediaDest(&r.Media)...)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		limit := int64(4 * 3600)
		switch {
		case r.State == model.ActPause:
			limit = 2 * 3600
		case r.State == model.ActWatched:
			limit = 30 * 60 // past the watched point, so only the credits remain
		case r.Media.DurationS > 0:
			left := float64(r.Media.DurationS) * (100 - min(r.Progress, 100)) / 100
			limit = int64(left) + 600
		}
		if now-r.UpdatedAt > limit {
			continue
		}
		r.Display = r.Media.Display()
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRule says who must watch a title before its files may be removed.
type DeleteRule struct {
	Instance     string
	ArrID        int64
	Kind         string // series or movie
	Title        string
	Year         int
	TVDB         int
	TMDB         int
	IMDB         string
	Users        []string
	Enabled      bool
	GraceMinutes int
	Tagged       bool // chosen by its tag in Sonarr or Radarr, not by a rule here
	// WholeSeries removes the whole show, not just watched episodes, once
	// every episode has been watched. It works with Enabled on or off.
	WholeSeries bool
	// KeepLast is how many of a show's newest episodes always stay, watched
	// or not. 0 keeps none. The whole show going (WholeSeries) takes them too.
	KeepLast int
}

const deleteRuleCols = `a.instance, a.arr_id, a.kind, COALESCE(a.title,''), COALESCE(a.year,0), COALESCE(a.tvdb,0), COALESCE(a.tmdb,0),
	COALESCE(a.imdb,''), COALESCE(r.users,'[]'), COALESCE(r.enabled,0), COALESCE(r.grace_minutes,60), COALESCE(r.whole_series,0), COALESCE(r.keep_last,0)`

func scanDeleteRules(rows *sql.Rows) ([]DeleteRule, error) {
	defer rows.Close()
	var out []DeleteRule
	for rows.Next() {
		var r DeleteRule
		var users string
		if err := rows.Scan(&r.Instance, &r.ArrID, &r.Kind, &r.Title, &r.Year, &r.TVDB, &r.TMDB, &r.IMDB, &users, &r.Enabled, &r.GraceMinutes, &r.WholeSeries, &r.KeepLast); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(users), &r.Users)
		out = append(out, r)
	}
	return out, rows.Err()
}

// TitleFilter narrows and orders the catalog on the Auto-delete page.
type TitleFilter struct {
	Search   string
	Kind     string // series | movie | "" for both
	Instance string // one Sonarr or Radarr, "" for all
	OnlyOn   bool   // only titles that will be deleted after watching
	OnlyOff  bool   // only titles that won't
	Person   string // only titles whose rule names this person
	Sort     string // one of TitleSorts; "" is by name
	Offset   int
}

// TitleSorts are the orders the catalog can be listed in.
var TitleSorts = map[string]string{
	"":       `a.title COLLATE NOCASE, a.instance`,
	"name-z": `a.title COLLATE NOCASE DESC, a.instance`,
	"newest": `COALESCE(a.year,0) DESC, a.title COLLATE NOCASE, a.instance`,
	"oldest": `COALESCE(NULLIF(a.year,0),9999), a.title COLLATE NOCASE, a.instance`,
	"ticked": `MAX(COALESCE(r.enabled,0), COALESCE(r.whole_series,0)) DESC, a.title COLLATE NOCASE, a.instance`,
	"source": `a.instance, a.title COLLATE NOCASE`,
	"wait":   `CASE WHEN r.enabled=1 OR r.whole_series=1 THEN r.grace_minutes ELSE -1 END DESC, a.title COLLATE NOCASE, a.instance`,
}

const titleFilterWhere = `a.deleted_at IS NULL AND (?1='' OR a.title LIKE ?1 ESCAPE '\') AND (?2=0 OR r.enabled=1 OR r.whole_series=1)
	AND (?3='' OR a.kind=?3) AND (?4='' OR a.instance=?4) AND (?5=0 OR (COALESCE(r.enabled,0)=0 AND COALESCE(r.whole_series,0)=0))
	AND (?6='' OR EXISTS (SELECT 1 FROM json_each(r.users) WHERE lower(value)=lower(?6)))`

// likeText turns what someone typed into a LIKE pattern that matches it as
// plain text: % and _ in a title are not wildcards. Words may be left out
// between the ones typed.
func likeText(v string) string {
	return strings.Join(strings.Fields(strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(v)), "%")
}

func (f TitleFilter) args() []any {
	like := ""
	if f.Search != "" {
		like = "%" + likeText(f.Search) + "%"
	}
	return []any{like, f.OnlyOn, f.Kind, f.Instance, f.OnlyOff, f.Person}
}

// DeleteTitles lists Sonarr, Radarr and Whisparr titles with their rules.
func (s *Store) DeleteTitles(ctx context.Context, search string, onlyOn bool, offset int) ([]DeleteRule, error) {
	return s.CatalogTitles(ctx, TitleFilter{Search: search, OnlyOn: onlyOn, Offset: offset})
}

// CatalogTitles is one page (100) of the catalog.
func (s *Store) CatalogTitles(ctx context.Context, f TitleFilter) ([]DeleteRule, error) {
	order, ok := TitleSorts[f.Sort]
	if !ok {
		order = TitleSorts[""]
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+deleteRuleCols+` FROM arr_items a
		LEFT JOIN autodelete_rules r ON r.instance=a.instance AND r.arr_id=a.arr_id
		WHERE `+titleFilterWhere+`
		ORDER BY `+order+` LIMIT 100 OFFSET ?7`, append(f.args(), max(f.Offset, 0))...)
	if err != nil {
		return nil, err
	}
	return scanDeleteRules(rows)
}

// CatalogCount is how many titles match, for "showing 1 to 100 of N".
func (s *Store) CatalogCount(ctx context.Context, f TitleFilter) int {
	var n int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM arr_items a
		LEFT JOIN autodelete_rules r ON r.instance=a.instance AND r.arr_id=a.arr_id WHERE `+titleFilterWhere, f.args()...).Scan(&n)
	return n
}

// TitleHint is one suggestion under the catalog's search box.
type TitleHint struct {
	Title    string `json:"title"`
	Year     int    `json:"year,omitempty"`
	Kind     string `json:"kind"`
	Instance string `json:"instance"`
}

// SuggestTitles returns a few catalog titles matching what has been typed so
// far: those that start with it first, then those that contain it.
func (s *Store) SuggestTitles(ctx context.Context, typed, kind, instance string, limit int) ([]TitleHint, error) {
	if typed == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 20 {
		limit = 8
	}
	t := likeText(typed)
	rows, err := s.DB.QueryContext(ctx, `SELECT COALESCE(a.title,''), COALESCE(a.year,0), a.kind, a.instance FROM arr_items a
		WHERE a.deleted_at IS NULL AND a.title LIKE ?1 ESCAPE '\' AND (?3='' OR a.kind=?3) AND (?4='' OR a.instance=?4)
		ORDER BY (a.title LIKE ?2 ESCAPE '\') DESC, a.title COLLATE NOCASE, a.instance LIMIT ?5`,
		"%"+t+"%", t+"%", kind, instance, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TitleHint
	for rows.Next() {
		var h TitleHint
		if err := rows.Scan(&h.Title, &h.Year, &h.Kind, &h.Instance); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ActiveDeleteRules returns switched-on rules that name at least one user. A
// rule with nobody assigned can never delete anything.
func (s *Store) ActiveDeleteRules(ctx context.Context) ([]DeleteRule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+deleteRuleCols+` FROM autodelete_rules r
		JOIN arr_items a ON r.instance=a.instance AND r.arr_id=a.arr_id
		WHERE (r.enabled=1 OR (r.whole_series=1 AND a.kind='series')) AND a.deleted_at IS NULL ORDER BY a.title COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	all, err := scanDeleteRules(rows)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, r := range all {
		if len(r.Users) > 0 {
			out = append(out, r)
		}
	}
	return out, nil
}

// SaveDeleteRule stores who must watch a title. It must exist in the archive.
// The title's whole-show choice is left as it was.
func (s *Store) SaveDeleteRule(ctx context.Context, instance string, arrID int64, users []string, enabled bool, graceMinutes int) error {
	return s.saveDeleteRule(ctx, instance, arrID, users, enabled, nil, graceMinutes)
}

// SaveDeleteRuleWhole is SaveDeleteRule that also sets whether the whole
// show goes once every episode is watched. Only a show can have that on.
func (s *Store) SaveDeleteRuleWhole(ctx context.Context, instance string, arrID int64, users []string, enabled, whole bool, graceMinutes int) error {
	return s.saveDeleteRule(ctx, instance, arrID, users, enabled, &whole, graceMinutes)
}

func (s *Store) saveDeleteRule(ctx context.Context, instance string, arrID int64, users []string, enabled bool, whole *bool, graceMinutes int) error {
	if whole != nil && *whole {
		var kind string
		_ = s.DB.QueryRowContext(ctx, `SELECT kind FROM arr_items WHERE instance=? AND arr_id=?`, instance, arrID).Scan(&kind)
		if kind != "series" {
			*whole = false
		}
	}
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM arr_items WHERE instance=? AND arr_id=? AND deleted_at IS NULL`, instance, arrID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return errors.New("that title is no longer in Sonarr or Radarr")
	}
	if users == nil {
		users = []string{}
	}
	if len(users) == 0 {
		// Nobody to watch it means nothing can ever be deleted.
		enabled = false
		off := false
		whole = &off
	}
	b, _ := json.Marshal(users)
	// A nil whole keeps what the title already has.
	var wholeArg any
	if whole != nil {
		wholeArg = *whole
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO autodelete_rules(instance,arr_id,users,enabled,grace_minutes,whole_series,updated_at) VALUES(?1,?2,?3,?4,?5,COALESCE(?6,0),?7)
		ON CONFLICT(instance,arr_id) DO UPDATE SET users=excluded.users, enabled=excluded.enabled,
		grace_minutes=excluded.grace_minutes, whole_series=COALESCE(?6,whole_series), updated_at=excluded.updated_at`,
		instance, arrID, string(b), enabled, max(graceMinutes, 0), wholeArg, time.Now().Unix())
	return err
}

// MaxKeepLast is the most newest episodes a show can be set to keep.
const MaxKeepLast = 500

// SetDeleteKeepLast sets how many of a show's newest episodes always stay.
// It is saved before the rule itself, so a rule is never on without it; on
// its own it switches nothing on.
func (s *Store) SetDeleteKeepLast(ctx context.Context, instance string, arrID int64, n int) error {
	if n < 0 || n > MaxKeepLast {
		return errors.New("the number of episodes to keep is out of range")
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO autodelete_rules(instance,arr_id,keep_last,updated_at)
		SELECT instance, arr_id, ?3, ?4 FROM arr_items WHERE instance=?1 AND arr_id=?2 AND kind='series' AND deleted_at IS NULL
		ON CONFLICT(instance,arr_id) DO UPDATE SET keep_last=excluded.keep_last, updated_at=excluded.updated_at`, instance, arrID, n, time.Now().Unix())
	if err != nil {
		return err
	}
	if c, _ := res.RowsAffected(); c == 0 && n > 0 {
		return errors.New("only a show in Sonarr can keep its newest episodes")
	}
	return nil
}

// PendingFor lists what is waiting to be deleted, or kept, of one title.
func (s *Store) PendingFor(ctx context.Context, instance, title string) ([]PendingDelete, error) {
	all, err := s.PendingDeletes(ctx)
	if err != nil {
		return nil, err
	}
	out := []PendingDelete{}
	for _, p := range all {
		if p.Source == instance && p.Title == title {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Item < out[j].Item })
	return out, nil
}

// Only a matching id can unlock a delete. A play with no ids, or with an id
// that contradicts the title's, never counts: same-named shows and remakes
// must not vouch for each other. ?1 tvdb, ?2 tmdb, ?3 imdb.
const showMatch = `((?1<>0 AND m.show_tvdb=?1) OR (?2<>0 AND m.show_tmdb=?2) OR (?3<>'' AND m.show_imdb=?3))
	AND (?1=0 OR m.show_tvdb IS NULL OR m.show_tvdb=?1) AND (?2=0 OR m.show_tmdb IS NULL OR m.show_tmdb=?2)
	AND (?3='' OR m.show_imdb IS NULL OR m.show_imdb=?3)`
const movieMatch = `((?1<>0 AND m.tvdb=?1) OR (?2<>0 AND m.tmdb=?2) OR (?3<>'' AND m.imdb=?3))
	AND (?1=0 OR m.tvdb IS NULL OR m.tvdb=?1) AND (?2=0 OR m.tmdb IS NULL OR m.tmdb=?2)
	AND (?3='' OR m.imdb IS NULL OR m.imdb=?3)`

// Special is what Sonarr says has a special's number now.
type Special struct {
	TVDB  int
	Aired string // RFC 3339 or 2006-01-02; empty when not known
}

// EpisodeWatches maps season and episode to each user's latest watch.
// specials has the TVDB id Sonarr gives each special: a play of an older one
// that had the same number doesn't count.
func (s *Store) EpisodeWatches(ctx context.Context, r DeleteRule, specials map[int]Special) (map[[2]int]map[string]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT m.season, m.episode, COALESCE(m.tvdb,0), lower(p.user), MAX(p.watched_at) FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='episode' AND m.season IS NOT NULL AND m.episode IS NOT NULL AND `+showMatch+` GROUP BY 1,2,3,4`, r.TVDB, r.TMDB, r.IMDB)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]int]map[string]int64{}
	for rows.Next() {
		var se, ep, tvdb int
		var user string
		var at int64
		if err := rows.Scan(&se, &ep, &tvdb, &user, &at); err != nil {
			return nil, err
		}
		if sp := specials[ep]; se == 0 && (tvdb != 0 && sp.TVDB != 0 && sp.TVDB != tvdb || tvdb == 0 && model.BeforeAiring(at, sp.Aired)) {
			continue
		}
		k := [2]int{se, ep}
		if out[k] == nil {
			out[k] = map[string]int64{}
		}
		out[k][user] = max(out[k][user], at)
	}
	return out, rows.Err()
}

// MovieWatches maps each user to their latest watch of a movie.
func (s *Store) MovieWatches(ctx context.Context, r DeleteRule) (map[string]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT lower(p.user), MAX(p.watched_at) FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='movie' AND `+movieMatch+` GROUP BY 1`, r.TVDB, r.TMDB, r.IMDB)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var user string
		var at int64
		if err := rows.Scan(&user, &at); err != nil {
			return nil, err
		}
		out[user] = at
	}
	return out, rows.Err()
}

func (s *Store) ruleWhere(r DeleteRule) (string, []any) {
	if r.Kind == "series" {
		return `m.kind='episode' AND ` + showMatch, []any{r.TVDB, r.TMDB, r.IMDB}
	}
	return `m.kind='movie' AND ` + movieMatch, []any{r.TVDB, r.TMDB, r.IMDB}
}

// playingNow is the condition for a session that is still on screen: playing
// or paused within the last 6 hours, or past the "watched" mark within the
// last 30 minutes (the credits). A stopped session never counts, so a title
// isn't held back for hours after someone finished it.
func playingNow() string {
	now := time.Now()
	return `((x.state IN ('` + model.ActStart + `','` + model.ActPause + `') AND x.updated_at > ` + itoa64(now.Add(-6*time.Hour).Unix()) + `)
		OR (x.state='` + model.ActWatched + `' AND x.updated_at > ` + itoa64(now.Add(-30*time.Minute).Unix()) + `))`
}

// BeingWatched reports whether anyone is playing this title right now. Unlike
// the checks above it also matches by name, because here a false match only
// delays a delete.
func (s *Store) BeingWatched(ctx context.Context, r DeleteRule) (bool, error) {
	where, args := s.ruleWhere(r)
	name := `m.kind='movie' AND lower(m.title)=lower(?4)`
	if r.Kind == "series" {
		name = `m.kind='episode' AND lower(m.show_title)=lower(?4)`
	}
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions x JOIN media m ON m.id=x.media_id WHERE ((`+where+`) OR (`+name+`))
		AND `+playingNow(), append(args, r.Title)...).Scan(&n)
	return n > 0, err
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TitleLibraries lists the Plex libraries holding a title, linking plays to
// the archive by Plex guid.
//
// Items already gone from Plex count too: once auto-delete has removed every
// watched episode, those are the only ones linked to plays, and the library
// they were in is still the show's library.
func (s *Store) TitleLibraries(ctx context.Context, r DeleteRule) ([]string, error) {
	where, args := s.ruleWhere(r)
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT i.section_title FROM plex_items i JOIN media m ON m.plex_guid=i.guid
		WHERE i.section_title IS NOT NULL AND `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// plexLibrary is one library of one Plex server, as the archive knows it.
type plexLibrary struct{ server, id, title string }

var plexLibCache struct {
	mu   sync.Mutex
	at   time.Time
	libs []plexLibrary
	srvs []string // every server in the archive, with or without libraries
	of   *Store
}

// plexLibraries lists the libraries in the Plex archive. It hops from one
// (server, library) to the next through their index, a seek each, instead of
// reading every archived item: a large music library is millions of rows.
// The answer is kept for five minutes; libraries rarely change.
func (s *Store) plexLibraries(ctx context.Context) ([]plexLibrary, []string, error) {
	plexLibCache.mu.Lock()
	defer plexLibCache.mu.Unlock()
	if plexLibCache.of == s && time.Since(plexLibCache.at) < 5*time.Minute {
		return plexLibCache.libs, plexLibCache.srvs, nil
	}
	var libs []plexLibrary
	var servers []string
	server := sql.NullString{}
	for {
		q, args := `SELECT MIN(server_id) FROM plex_items`, []any{}
		if server.Valid {
			q, args = `SELECT MIN(server_id) FROM plex_items WHERE server_id > ?`, []any{server.String}
		}
		var next sql.NullString
		if err := s.DB.QueryRowContext(ctx, q, args...).Scan(&next); err != nil {
			return nil, nil, err
		}
		if !next.Valid {
			break
		}
		server = next
		servers = append(servers, server.String)
		section := sql.NullString{}
		for {
			q, args := `SELECT MIN(section_id) FROM plex_items WHERE server_id = ? AND section_id IS NOT NULL`, []any{server.String}
			if section.Valid {
				q, args = `SELECT MIN(section_id) FROM plex_items WHERE server_id = ? AND section_id > ?`, []any{server.String, section.String}
			}
			var nextSec sql.NullString
			if err := s.DB.QueryRowContext(ctx, q, args...).Scan(&nextSec); err != nil {
				return nil, nil, err
			}
			if !nextSec.Valid {
				break
			}
			section = nextSec
			var title sql.NullString
			err := s.DB.QueryRowContext(ctx, `SELECT section_title FROM plex_items WHERE server_id=? AND section_id=? AND deleted_at IS NULL
				AND section_title IS NOT NULL LIMIT 1`, server.String, section.String).Scan(&title)
			if err == nil && title.Valid {
				libs = append(libs, plexLibrary{server.String, section.String, title.String})
			}
		}
	}
	plexLibCache.libs, plexLibCache.srvs, plexLibCache.at, plexLibCache.of = libs, servers, time.Now(), s
	return libs, servers, nil
}

// PlexLibraryNames lists libraries seen in the Plex archive, by name.
func (s *Store) PlexLibraryNames(ctx context.Context) ([]string, error) {
	libs, _, err := s.plexLibraries(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, l := range libs {
		if !seen[l.title] {
			seen[l.title] = true
			out = append(out, l.title)
		}
	}
	sort.Strings(out)
	return out, nil
}

// PlexShowTitles gives the names of these archived shows, gone from Plex or
// not, in lower case.
func (s *Store) PlexShowTitles(ctx context.Context, keys []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, k := range keys {
		var t sql.NullString
		err := s.DB.QueryRowContext(ctx, `SELECT title FROM plex_items WHERE rating_key = ? AND type = 'show' ORDER BY deleted_at IS NOT NULL LIMIT 1`, k).Scan(&t)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if t.Valid && t.String != "" {
			out[strings.ToLower(t.String)] = true
		}
	}
	return out, nil
}

// SonarrFolders lists the folder names (the last part of each path, in lower
// case) of every series in Sonarr, to tell its files from DVR recordings.
func (s *Store) SonarrFolders(ctx context.Context) (map[string]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT a.path FROM arr_items a WHERE a.kind = 'series' AND a.path IS NOT NULL AND a.path <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		p = strings.TrimRight(strings.ReplaceAll(p, "\\", "/"), "/")
		if i := strings.LastIndex(p, "/"); i >= 0 {
			p = p[i+1:]
		}
		if p != "" {
			out[strings.ToLower(p)] = true
		}
	}
	return out, rows.Err()
}

// Recording is one .ts episode file in a DVR library, from the archive.
type Recording struct {
	Show, Section, RatingKey, File string
	Season, Episode                int
}

// PlexKeysByGuid lists the Plex items for one episode or movie (by its Plex
// guid), apart from one: e.g. Sonarr's copy of a DVR recording.
func (s *Store) PlexKeysByGuid(ctx context.Context, guid, except string) ([]string, error) {
	if guid == "" {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT rating_key FROM plex_items WHERE guid=? AND rating_key<>? AND deleted_at IS NULL`, guid, except)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out = append(out, k)
		}
	}
	return out, rows.Err()
}

// PlexKeysByGuids is PlexKeysByGuid for many at once: for each guid, its
// Plex items.
func (s *Store) PlexKeysByGuids(ctx context.Context, guids []string) (map[string][]string, error) {
	out := map[string][]string{}
	for start := 0; start < len(guids); start += 400 {
		part := guids[start:min(start+400, len(guids))]
		args := make([]any, len(part))
		for i, g := range part {
			args[i] = g
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT guid, rating_key FROM plex_items WHERE deleted_at IS NULL AND guid IN (?`+strings.Repeat(",?", len(part)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var g, k string
			if rows.Scan(&g, &k) == nil {
				out[g] = append(out[g], k)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// MarkPlexTreeGone records that Plex no longer has an item, nor anything under
// it (a show's seasons and episodes). What is under an artist or an album is
// left to Plex naming it, or to the count after a scan: finding it here would
// read every track.
func (s *Store) MarkPlexTreeGone(ctx context.Context, serverID, ratingKey string) error {
	var id int64
	var typ, section, title, show string
	err := s.DB.QueryRowContext(ctx, `SELECT id, type, COALESCE(section_id,''), COALESCE(title,''), COALESCE(parent_title,'') FROM plex_items
		WHERE server_id=? AND rating_key=? AND deleted_at IS NULL`, serverID, ratingKey).Scan(&id, &typ, &section, &title, &show)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ids := []int64{id}
	under := func(q string, args ...any) error {
		rows, err := s.DB.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n int64
			if err := rows.Scan(&n); err != nil {
				return err
			}
			ids = append(ids, n)
		}
		return rows.Err()
	}
	switch typ {
	case "show":
		if err = under(plexSeasonsUnderSQL, serverID, section, ratingKey); err == nil {
			err = under(plexEpisodesUnderSQL+` AND grandparent_key=?`, title, serverID, ratingKey)
		}
	case "season":
		err = under(plexEpisodesUnderSQL+` AND parent_key=?`, show, serverID, ratingKey)
	}
	if err != nil {
		return err
	}
	defer s.archGen.Add(1)
	now := time.Now().Unix()
	for part := range slices.Chunk(ids, 400) {
		args := []any{now}
		for _, n := range part {
			args = append(args, n)
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE plex_items SET deleted_at=? WHERE id IN (?`+strings.Repeat(",?", len(part)-1)+`)`, args...); err != nil {
			return err
		}
	}
	ForgetPlexShows()
	return nil
}

const (
	plexSeasonsUnderSQL  = `SELECT id FROM plex_items INDEXED BY plex_items_sect WHERE server_id=? AND section_id=? AND type='season' AND deleted_at IS NULL AND parent_key=?`
	plexEpisodesUnderSQL = `SELECT id FROM plex_items INDEXED BY plex_items_show WHERE type='episode' AND grandparent_title=? AND server_id=? AND deleted_at IS NULL`
)

// PlexItemCount is how many items the copy holds of one library.
func (s *Store) PlexItemCount(ctx context.Context, serverID, section string) (n int, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM plex_items WHERE server_id=? AND section_id=? AND deleted_at IS NULL`, serverID, section).Scan(&n)
	return n, err
}

// MarkPlexItemGone records that Plex no longer has an item, so nothing keeps
// asking for it before the next full archive notices.
func (s *Store) MarkPlexItemGone(ctx context.Context, ratingKey string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE plex_items SET deleted_at=? WHERE rating_key=? AND deleted_at IS NULL`, time.Now().Unix(), ratingKey)
	_, err = s.counted(res, err)
	ForgetPlexShows()
	return err
}

// Recordings lists the .ts episodes in these libraries.
func (s *Store) Recordings(ctx context.Context, libraries []string) ([]Recording, error) {
	libs, _, err := s.plexLibraries(ctx)
	if err != nil {
		return nil, err
	}
	var out []Recording
	for _, want := range libraries {
		for _, l := range libs {
			if l.title != want {
				continue
			}
			// INDEXED BY: left to itself SQLite picks plex_items_sect and reads
			// every episode's row to test its file name (about 11 s on a large
			// library). plex_items_ts holds only the recordings.
			rows, err := s.DB.QueryContext(ctx, `SELECT COALESCE(grandparent_title,''), rating_key, file, COALESCE(parent_idx,0), COALESCE(idx,0)
				FROM plex_items INDEXED BY plex_items_ts
				WHERE server_id=? AND section_id=? AND type='episode' AND deleted_at IS NULL AND lower(file) LIKE '%.ts'`, l.server, l.id)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				r := Recording{Section: want}
				if err := rows.Scan(&r.Show, &r.RatingKey, &r.File, &r.Season, &r.Episode); err != nil {
					rows.Close()
					return nil, err
				}
				out = append(out, r)
			}
			rows.Close()
		}
	}
	return out, nil
}

// SonarrSeries lists the series in Sonarr: instance, id and title.
func (s *Store) SonarrSeries(ctx context.Context) ([]ArrItem, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT instance, arr_id, COALESCE(title,''), COALESCE(tvdb,0) FROM arr_items WHERE kind='series' AND deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArrItem
	for rows.Next() {
		var a ArrItem
		if err := rows.Scan(&a.Instance, &a.ArrID, &a.Title, &a.TVDB); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AddDeleteWait lengthens every title's own wait by some minutes (see
// core.FoldSharedWait).
func (s *Store) AddDeleteWait(ctx context.Context, minutes int) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE autodelete_rules SET grace_minutes = grace_minutes + ?`, minutes)
	return err
}

// DeleteLogRow records one deletion attempt.
type DeleteLogRow struct {
	At                                   int64
	Instance, Title, Item, Users, Status string
}

// LogDelete keeps a permanent record of what was removed and why.
//
// A failure that was already logged for the same file in the last day isn't
// logged again: the check retries every few minutes.
func (s *Store) LogDelete(ctx context.Context, r DeleteLogRow) error {
	if strings.HasPrefix(strings.TrimSpace(r.Status), "failed") || strings.HasPrefix(strings.TrimSpace(r.Status), "skipped") {
		var n int
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM autodelete_log WHERE instance=? AND title=? AND item=? AND status=? AND at > ?`,
			r.Instance, r.Title, r.Item, strings.TrimSpace(r.Status), time.Now().Add(-24*time.Hour).Unix()).Scan(&n)
		if n > 0 {
			return nil
		}
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO autodelete_log(at,instance,title,item,users,status) VALUES(?,?,?,?,?,?)`,
		time.Now().Unix(), r.Instance, r.Title, r.Item, r.Users, strings.TrimSpace(r.Status))
	return err
}

// DeleteLog returns the newest deletion records.
func (s *Store) DeleteLog(ctx context.Context, limit int) ([]DeleteLogRow, error) {
	return s.DeleteLogPage(ctx, DeleteLogFilter{}, limit, 0)
}

// DeleteLogFilter narrows the deletion records. Search matches the title and
// episode; Result is "deleted", "failed" (anything else) or "" for both.
type DeleteLogFilter struct{ Search, Result string }

const deleteLogWhere = ` WHERE instr(lower(title || ' ' || item), lower(?1)) > 0
	AND (?2='' OR (?2='deleted') = (status LIKE 'deleted%'))`

// DeleteLogCount is how many records match.
func (s *Store) DeleteLogCount(ctx context.Context, f DeleteLogFilter) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM autodelete_log`+deleteLogWhere, f.Search, f.Result).Scan(&n)
	return n, err
}

// DeleteLogPage returns matching records, newest first.
func (s *Store) DeleteLogPage(ctx context.Context, f DeleteLogFilter, limit, offset int) ([]DeleteLogRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT at, instance, title, item, users, status FROM autodelete_log`+deleteLogWhere+
		` ORDER BY id DESC LIMIT ?3 OFFSET ?4`, f.Search, f.Result, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeleteLogRow
	for rows.Next() {
		var r DeleteLogRow
		if err := rows.Scan(&r.At, &r.Instance, &r.Title, &r.Item, &r.Users, &r.Status); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------- the waiting list ----------

// PendingDelete is a file that met its rule and is waiting out the delay, or
// one the owner chose to keep.
type PendingDelete struct {
	Key     string
	Source  string
	Title   string
	Item    string
	Detail  string // the file's path when it was scheduled
	ReadyAt int64
	DueAt   int64
	Kept    bool
}

// PendingDeletes returns the waiting list by key.
func (s *Store) PendingDeletes(ctx context.Context) (map[string]PendingDelete, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT key, source, title, item, COALESCE(detail,''), ready_at, due_at, state FROM autodelete_pending`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]PendingDelete{}
	for rows.Next() {
		var p PendingDelete
		var state string
		if err := rows.Scan(&p.Key, &p.Source, &p.Title, &p.Item, &p.Detail, &p.ReadyAt, &p.DueAt, &state); err != nil {
			return nil, err
		}
		p.Kept = state == "kept"
		out[p.Key] = p
	}
	return out, rows.Err()
}

// SchedulePendingDelete starts the wait for a file. One already waiting or
// kept is left as it is.
func (s *Store) SchedulePendingDelete(ctx context.Context, p PendingDelete) error {
	_, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO autodelete_pending(key,source,title,item,detail,ready_at,due_at,state) VALUES(?,?,?,?,?,?,?,'pending')`,
		p.Key, p.Source, p.Title, p.Item, ns(p.Detail), p.ReadyAt, p.DueAt)
	return err
}

// KeepPendingDelete marks a file as never to be deleted, whether or not it
// was already waiting.
func (s *Store) KeepPendingDelete(ctx context.Context, p PendingDelete) error {
	now := time.Now().Unix()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO autodelete_pending(key,source,title,item,detail,ready_at,due_at,state) VALUES(?,?,?,?,?,?,?,'kept')
		ON CONFLICT(key) DO UPDATE SET state='kept'`, p.Key, p.Source, p.Title, p.Item, ns(p.Detail), now, now)
	return err
}

// DropPendingDelete forgets a file: after it is deleted, when it no longer
// meets its rule, or when the owner allows a kept file again.
func (s *Store) DropPendingDelete(ctx context.Context, key string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM autodelete_pending WHERE key=?`, key)
	return err
}

// PlexKeysForRule lists the Plex library items of a title's episodes (or the
// movie) that have been played, found through each play's Plex id.
func (s *Store) PlexKeysForRule(ctx context.Context, r DeleteRule) (map[[2]int][]string, error) {
	where, args := s.ruleWhere(r)
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT COALESCE(m.season,0), COALESCE(m.episode,0), i.rating_key
		FROM plex_items i JOIN media m ON m.plex_guid=i.guid WHERE i.deleted_at IS NULL AND `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]int][]string{}
	for rows.Next() {
		var se, ep int
		var key string
		if err := rows.Scan(&se, &ep, &key); err != nil {
			return nil, err
		}
		out[[2]int{se, ep}] = append(out[[2]int{se, ep}], key)
	}
	return out, rows.Err()
}

// ArrTagged returns the titles of an instance carrying one of the given tag
// ids, as rules with nobody assigned yet.
func (s *Store) ArrTagged(ctx context.Context, instance string, tagIDs map[int]bool) ([]DeleteRule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+deleteRuleCols+`, a.data FROM arr_items a
		LEFT JOIN autodelete_rules r ON r.instance=a.instance AND r.arr_id=a.arr_id
		WHERE a.instance=? AND a.deleted_at IS NULL`, instance)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeleteRule
	for rows.Next() {
		var r DeleteRule
		var users string
		var data []byte
		if err := rows.Scan(&r.Instance, &r.ArrID, &r.Kind, &r.Title, &r.Year, &r.TVDB, &r.TMDB, &r.IMDB, &users, &r.Enabled, &r.GraceMinutes, &r.WholeSeries, &r.KeepLast, &data); err != nil {
			return nil, err
		}
		raw, err := unpack(data)
		if err != nil {
			continue
		}
		var d struct {
			Tags []int `json:"tags"`
		}
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		for _, id := range d.Tags {
			if tagIDs[id] {
				_ = json.Unmarshal([]byte(users), &r.Users)
				r.Tagged = true
				out = append(out, r)
				break
			}
		}
	}
	return out, rows.Err()
}

// PlexShowNamesIn lists the shows in the given libraries for a page to offer:
// key, name and library only. It never opens a show's stored Plex record,
// which PlexShowsIn does for every show.
func (s *Store) PlexShowNamesIn(ctx context.Context, libraries []string) ([]PlexEntry, error) {
	return s.plexShowNames(ctx, libraries, false)
}

// PlexShowNamesForPage is PlexShowNamesIn for showing on a page: once the list
// has been worked out, the page never waits for it again. Deleting uses
// PlexShowNamesIn, which is never stale.
func (s *Store) PlexShowNamesForPage(ctx context.Context, libraries []string) ([]PlexEntry, error) {
	return s.plexShowNames(ctx, libraries, true)
}

func (s *Store) plexShowNames(ctx context.Context, libraries []string, page bool) ([]PlexEntry, error) {
	key := strings.Join(libraries, "\x00")
	showNamesCache.mu.Lock()
	if c, ok := showNamesCache.m[key]; ok && showNamesCache.of == s {
		// Working the list out takes seconds on a large library. A remembered
		// list that has gone stale is still shown, and a fresh one is worked
		// out behind it for the next visit.
		if !c.stale && time.Since(c.at) < 5*time.Minute {
			showNamesCache.mu.Unlock()
			return c.shows, nil
		}
		if !page {
			showNamesCache.mu.Unlock()
			return s.plexShowNamesNow(ctx, key, libraries)
		}
		if !showNamesCache.busy[key] {
			if showNamesCache.busy == nil {
				showNamesCache.busy = map[string]bool{}
			}
			showNamesCache.busy[key] = true
			go func() {
				bg, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
				defer done()
				_, _ = s.plexShowNamesNow(bg, key, libraries)
				showNamesCache.mu.Lock()
				delete(showNamesCache.busy, key)
				showNamesCache.mu.Unlock()
			}()
		}
		showNamesCache.mu.Unlock()
		return c.shows, nil
	}
	showNamesCache.mu.Unlock()
	return s.plexShowNamesNow(ctx, key, libraries)
}

// PlexShowNamesKnown says whether a DVR shows list for these libraries has
// been worked out, so a page can show without waiting for it.
func (s *Store) PlexShowNamesKnown(libraries []string) bool {
	showNamesCache.mu.Lock()
	defer showNamesCache.mu.Unlock()
	_, ok := showNamesCache.m[strings.Join(libraries, "\x00")]
	return ok && showNamesCache.of == s
}

// plexShowNamesNow works the DVR shows list out and remembers it.
func (s *Store) plexShowNamesNow(ctx context.Context, key string, libraries []string) ([]PlexEntry, error) {
	libs, _, err := s.plexLibraries(ctx)
	if err != nil {
		return nil, err
	}
	var out []PlexEntry
	for _, want := range libraries {
		for _, l := range libs {
			if l.title != want {
				continue
			}
			// Only shows with at least one .ts file: Plex DVR records to .ts, so
			// a show without one has no recordings to delete. The shows with
			// recordings are found in one pass over the library's episodes;
			// asking show by show took seconds on a large library.
			withTS := map[string]bool{}
			rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT grandparent_title FROM plex_items
				WHERE server_id=? AND section_id=? AND type='episode' AND deleted_at IS NULL AND lower(file) LIKE '%.ts'`, l.server, l.id)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var t sql.NullString
				if rows.Scan(&t) == nil && t.Valid {
					withTS[t.String] = true
				}
			}
			rows.Close()
			if len(withTS) == 0 {
				continue
			}
			rows, err = s.DB.QueryContext(ctx, `SELECT rating_key, COALESCE(title,'') FROM plex_items
				WHERE server_id=? AND section_id=? AND type='show' AND deleted_at IS NULL ORDER BY title COLLATE NOCASE`, l.server, l.id)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				p := PlexEntry{Section: want}
				if err := rows.Scan(&p.RatingKey, &p.Title); err != nil {
					rows.Close()
					return nil, err
				}
				if withTS[p.Title] {
					out = append(out, p)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
	}
	if len(out) == 0 && len(libraries) > 0 {
		var err error
		if out, err = s.PlexShowsIn(ctx, libraries); err != nil { // items archived without a library id
			return nil, err
		}
	}
	showNamesCache.mu.Lock()
	if showNamesCache.of != s || showNamesCache.m == nil {
		showNamesCache.of, showNamesCache.m = s, map[string]cachedShowNames{}
	}
	showNamesCache.m[key] = cachedShowNames{at: time.Now(), shows: out}
	showNamesCache.mu.Unlock()
	return out, nil
}

// ForgetPlexShows drops the remembered DVR shows list, after the Plex archive
// changes.
func ForgetPlexShows() {
	showNamesCache.mu.Lock()
	for k, c := range showNamesCache.m { // still shown until a fresh list is ready
		c.stale = true
		showNamesCache.m[k] = c
	}
	showNamesCache.mu.Unlock()
}

// showNamesCache keeps the DVR shows list for a few minutes: every Auto-delete
// page load asks, and recordings change far less often than that.
var showNamesCache struct {
	mu   sync.Mutex
	of   *Store
	m    map[string]cachedShowNames
	busy map[string]bool // lists being worked out in the background
}

type cachedShowNames struct {
	at    time.Time
	stale bool // the Plex archive has run since
	shows []PlexEntry
}

// PlexShowsIn lists the archived shows in the given libraries.
func (s *Store) PlexShowsIn(ctx context.Context, libraries []string) ([]PlexEntry, error) {
	var out []PlexEntry
	libs, servers, err := s.plexLibraries(ctx)
	if err != nil {
		return nil, err
	}
	for _, want := range libraries {
		// By the library's own index: its name alone would read the whole archive.
		for _, l := range libs {
			if l.title != want {
				continue
			}
			got, err := s.plexEntries(ctx, `server_id=? AND section_id=? AND type='show' ORDER BY title COLLATE NOCASE`, l.server, l.id)
			if err != nil {
				return nil, err
			}
			out = append(out, got...)
		}
		// Items archived without a library id only carry its name.
		for _, srv := range servers {
			got, err := s.plexEntries(ctx, `server_id=? AND section_id IS NULL AND type='show' AND section_title=? ORDER BY title COLLATE NOCASE`, srv, want)
			if err != nil {
				return nil, err
			}
			out = append(out, got...)
		}
	}
	return out, nil
}

// WatchedByGuid maps each person (lower case) to their latest play of the
// item with this Plex id.
func (s *Store) WatchedByGuid(ctx context.Context, guid string) (map[string]int64, error) {
	out := map[string]int64{}
	if guid == "" {
		return out, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT lower(p.user), MAX(p.watched_at) FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.plex_guid=? GROUP BY 1`, guid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u string
		var at int64
		if err := rows.Scan(&u, &at); err != nil {
			return nil, err
		}
		out[u] = at
	}
	return out, rows.Err()
}

// PlayingEpisode is an episode someone has on screen now.
type PlayingEpisode struct {
	Show            string
	Season, Episode int
	Numbered        bool // false when its season or episode number isn't known
	GUID            string
}

// Holds reports whether this session is a reason to leave an episode's file
// alone: it is that episode, or it is of the same show and can't be told apart.
func (p PlayingEpisode) Holds(show string, season, episode int, guid string) bool {
	if guid != "" && p.GUID == guid {
		return true
	}
	return strings.EqualFold(p.Show, show) && (!p.Numbered || (p.Season == season && p.Episode == episode))
}

// PlayingEpisodes lists the episodes on screen now (see playingNow).
func (s *Store) PlayingEpisodes(ctx context.Context) ([]PlayingEpisode, error) {
	return s.playingEpisodes(ctx, "1=1")
}

// PlayingForRule lists the episodes of a series rule's show on screen now. It
// also matches by name, because a false match only delays a delete.
func (s *Store) PlayingForRule(ctx context.Context, r DeleteRule) ([]PlayingEpisode, error) {
	where, args := s.ruleWhere(r)
	return s.playingEpisodes(ctx, `((`+where+`) OR lower(m.show_title)=lower(?4))`, append(args, r.Title)...)
}

func (s *Store) playingEpisodes(ctx context.Context, where string, args ...any) ([]PlayingEpisode, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT COALESCE(m.show_title,''), m.season, m.episode, COALESCE(m.plex_guid,'')
		FROM sessions x JOIN media m ON m.id=x.media_id WHERE m.kind='episode' AND `+where+` AND `+playingNow(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlayingEpisode
	for rows.Next() {
		var p PlayingEpisode
		var season, episode sql.NullInt64
		if err := rows.Scan(&p.Show, &season, &episode, &p.GUID); err != nil {
			return nil, err
		}
		p.Season, p.Episode = int(season.Int64), int(episode.Int64)
		p.Numbered = season.Valid && episode.Valid
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteRuleOf is one Sonarr, Radarr or Whisparr title with its rule.
func (s *Store) DeleteRuleOf(ctx context.Context, instance string, arrID int64) (DeleteRule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+deleteRuleCols+` FROM arr_items a
		LEFT JOIN autodelete_rules r ON r.instance=a.instance AND r.arr_id=a.arr_id
		WHERE a.deleted_at IS NULL AND a.instance=? AND a.arr_id=?`, instance, arrID)
	if err != nil {
		return DeleteRule{}, err
	}
	got, err := scanDeleteRules(rows)
	if err != nil || len(got) == 0 {
		return DeleteRule{}, errors.Join(err, sql.ErrNoRows)
	}
	return got[0], nil
}

// DeleteRulesFor is the Sonarr, Radarr or Whisparr titles matching one of
// these ids (kind series or movie), each with its rule. A title in two
// copies (say Radarr and Radarr 2) comes back twice.
func (s *Store) DeleteRulesFor(ctx context.Context, kind string, tmdb, tvdb int, imdb string) ([]DeleteRule, error) {
	if tmdb == 0 && tvdb == 0 && imdb == "" {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+deleteRuleCols+` FROM arr_items a
		LEFT JOIN autodelete_rules r ON r.instance=a.instance AND r.arr_id=a.arr_id
		WHERE a.deleted_at IS NULL AND a.kind=? AND ((?<>0 AND a.tmdb=?) OR (?<>0 AND a.tvdb=?) OR (?<>'' AND a.imdb=?))
		ORDER BY a.instance`, kind, tmdb, tmdb, tvdb, tvdb, imdb, imdb)
	if err != nil {
		return nil, err
	}
	return scanDeleteRules(rows)
}
