// Package store is the SQLite persistence layer.
//
// SQLite in WAL mode handles decades of personal watch history easily:
// 50 years x 20 plays/day is ~365k rows, and SQLite stays fast into the
// hundreds of millions. It also needs no separate server, which keeps
// memory and CPU use low. Backups are one file (see Backup).
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver" // pure Go, no CGO
	_ "github.com/ncruces/go-sqlite3/vfs/xts"

	"github.com/DrSeussFreak/BackTrackarr/internal/memlimit"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/vault"
)

//go:embed schema.sql
var schema string

// Two plays of the same item by the same user within this window are treated
// as one play (covers duplicates between webhook, poller, and imports).
const dedupeWindow = 3 * 60 * 60

type Store struct {
	// CheckHook, in tests, makes a backup's check fail: "copy" is a new
	// copy's, "test" a finished backup's.
	CheckHook func(what string) error
	DB        *sql.DB
	dir       string
	enc       *Encryption // nil when encryption is off

	lastYear  keptYear // the year in review worked out last
	yearMu    sync.Mutex
	yearAsked atomic.Int64 // when someone last opened it

	longShows chan string // shows whose episodes took reading one by one (show_lists.go)
	keptShows keptShows   // the shows looked at last

	names     *names // what search looks through; nil until they are read
	namesUsed bool   // someone searched since
	namesMu   sync.Mutex

	// gen counts writes to plays and media. Stats results are cached per user
	// and reused until gen changes, so dashboard loads stay cheap on large
	// histories.
	gen        atomic.Int64
	statsMu    sync.Mutex
	statsCache map[string]cachedStats

	// Background rebuilds of those totals (stats_fast.go).
	statsBusy    atomic.Bool
	statsLastRun atomic.Int64
	statsCost    atomic.Int64    // how long the last rebuild took, in nanoseconds
	statsWant    map[string]bool // people waiting for a rebuild, under statsMu

	// CompressBackups compresses unencrypted snapshots with zstd (BACKUP_COMPRESS,
	// on by default). Encrypted and standard backups are always compressed.
	CompressBackups bool
	// backupMu keeps a new backup (and its rotation) from running while an
	// older backup is being recompressed.
	backupMu sync.Mutex

	// Same idea for book and game stats.
	shelfGen   atomic.Int64
	shelfMu    sync.Mutex
	shelfCache map[string]cachedShelf
	shelfWant  map[string]bool // kinds a page is waiting for
	famMu      sync.Mutex
	// Totals of the records kept from imports (imports.go).
	extrasGen atomic.Int64
	extrasMu  sync.Mutex
	extras    []NameCount
	extrasAt  int64
	extrasOK  bool
	// The watchlist copies watchlist records kept from imports once per
	// change to those records (watching.go).
	// Who has plays and how many, and how many plays came from each source:
	// asked on many pages, and each reads every play (gencache.go).
	usersC    genCache[[]NameCount]
	usersOnce sync.Once   // the counts saved before the last restart are read once
	hiddenC   hiddenCache // totals less what is hidden from someone

	// followedC is FollowedTitles per person, for the calendar.
	followedMu sync.Mutex
	followedC  map[string]*genCache[map[string]bool]
	sourcesC   genCache[[]NameCount]
	// playedC is playedTitles per person, for the report's never-watched.
	playedMu sync.Mutex
	playedC  map[string]*genCache[*played]
	// What each person has played, for filtering recommendations (famMu).
	seenSets map[string]cachedSeen
	seenBusy map[string]bool // a watched set being rebuilt behind a page (famMu)

	// The library page's counts, and what says they may have changed.
	archGen     atomic.Int64
	archMu      sync.Mutex
	archSum     *ArchiveSummary
	archSumGen  int64
	archSumAt   time.Time
	archSumCost time.Duration

	shelfBusy atomic.Bool
	shelfCost atomic.Int64 // how long the last rebuild took, in nanoseconds
}

type cachedStats struct {
	gen  int64
	year int
	st   *Stats
}

// Open opens an unencrypted database.
func Open(dir string) (*Store, error) { return OpenWith(dir, nil) }

// OpenWith opens the database, using the unlocked vault if there is one.
func OpenWith(dir string, enc *Encryption) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	// SQLite reports an unwritable folder as "out of memory (14)".
	probe, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return nil, fmt.Errorf("data folder %s is not writable by this process (uid %d): %w; "+
			"fix it on the host with: sudo chown -R %d:%d <the folder mounted at %s>, or remove the \"user:\" line so BackTrackarr can fix it by itself", dir, os.Getuid(), err, os.Getuid(), os.Getgid(), dir)
	}
	probe.Close()
	os.Remove(probe.Name())
	path := filepath.Join(dir, dbFileName)
	migrateOldName(dir, path)
	var key []byte
	if enc != nil {
		key = enc.Key
	}
	db, err := openDB(path, key)
	if err != nil {
		return nil, err
	}
	return &Store{DB: db, dir: dir, enc: enc, CompressBackups: true, longShows: make(chan string, 20)}, nil
}

// maxConns is the size of the connection pool. WAL lets readers run beside
// the one writer, so more connections mean pages don't queue behind jobs:
// with 4, the startup jobs' first passes held them all and pages waited a
// minute or more after a restart. Each connection is its own SQLite instance
// with its own memory, so a small container keeps 8 by giving each a small
// cache (see dbPragmas).
func maxConns() int { return 8 }

// busyTimeoutMS is how long a single write waits for another writer.
var busyTimeoutMS = 30000

func dbParams() string {
	return fmt.Sprintf("_txlock=immediate&_pragma=busy_timeout(%d)", busyTimeoutMS) + dbPragmas()
}

// dbPragmas sizes SQLite's memory to the container. The page cache, memory
// temp tables and mmap are per connection, so on a small limit they stay
// small: 8 connections with a 64 MB cache each got a 128 MB container killed.
func dbPragmas() string {
	mem := "&_pragma=cache_size(-65536)&_pragma=temp_store(MEMORY)&_pragma=mmap_size(268435456)" +
		"&_pragma=soft_heap_limit(100663296)"
	if memlimit.Small() {
		// 8 connections at 2 MB peak at about the same memory as 4 at 4 MB
		// (56 MB in a test of 12 heavy sorts at once).
		mem = "&_pragma=cache_size(-2000)&_pragma=temp_store(FILE)&_pragma=soft_heap_limit(8388608)"
	}
	return "&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)" + mem +
		"&_pragma=journal_size_limit(67108864)&_pragma=wal_autocheckpoint(2000)"
}

// openDB opens a database file and brings its schema up to date.
func openDB(path string, key []byte) (*sql.DB, error) {
	dsn, err := sqliteDSN(path, key, dbParams())
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, errors.New("couldn't open the database")
	}
	// Enough connections that pages still get one while background jobs
	// (startup has about 20 of them) each hold one.
	n := maxConns()
	db.SetMaxOpenConns(n)
	db.SetMaxIdleConns(n)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	for _, stmt := range strings.Split(schema, ";\n") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("schema: %w\n%s", err, stmt)
		}
	}
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		db.Close()
		return nil, err
	}
	optimize(db, true)
	return db, nil
}

// optimize refreshes the query planner's statistics where they are missing
// or out of date. analysis_limit keeps it to a quick sample of each index,
// so it takes milliseconds even on a long history. A failure only means the
// planner keeps its old numbers.
func optimize(db *sql.DB, start bool) {
	q := "PRAGMA optimize"
	if start {
		q = "PRAGMA optimize=0x10002" // also tables never analyzed, as on a new connection
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = conn.ExecContext(ctx, "PRAGMA analysis_limit=1000")
	_, _ = conn.ExecContext(ctx, q)
}

func (s *Store) Close() error {
	optimize(s.DB, false)
	return s.DB.Close()
}

func ns(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func ni(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func epNum(m *model.Media, v int) any {
	if m.Kind == model.Track && v == 0 {
		return nil
	}
	if m.Kind == model.Movie {
		return nil
	}
	return v
}

// ---------- media ----------

const mediaCols = `m.id, m.kind, m.title, COALESCE(m.year,0), COALESCE(m.show_title,''), COALESCE(m.album,''), COALESCE(m.season,0), COALESCE(m.episode,0), COALESCE(m.duration_s,0),
 COALESCE(m.imdb,''), COALESCE(m.tmdb,0), COALESCE(m.tvdb,0), COALESCE(m.trakt,0), COALESCE(m.mbid,''),
 COALESCE(m.show_imdb,''), COALESCE(m.show_tmdb,0), COALESCE(m.show_tvdb,0), COALESCE(m.show_trakt,0),
 COALESCE(m.plex_guid,''), COALESCE(m.plex_key,'')`

func mediaDest(m *model.Media) []any {
	return []any{&m.ID, &m.Kind, &m.Title, &m.Year, &m.ShowTitle, &m.Album, &m.Season, &m.Episode, &m.DurationS,
		&m.IDs.IMDB, &m.IDs.TMDB, &m.IDs.TVDB, &m.IDs.Trakt, &m.IDs.MBID,
		&m.ShowIDs.IMDB, &m.ShowIDs.TMDB, &m.ShowIDs.TVDB, &m.ShowIDs.Trakt,
		&m.PlexGUID, &m.PlexKey}
}

func (s *Store) GetMedia(ctx context.Context, id int64) (model.Media, error) {
	var m model.Media
	err := s.q(ctx).QueryRowContext(ctx, `SELECT `+mediaCols+` FROM media m WHERE m.id=?`, id).Scan(mediaDest(&m)...)
	return m, err
}

type candidate struct {
	ok   bool
	q    string
	args []any
}

// findID locates an existing media row matching m, trying the most specific
// identifiers first. Returns 0 if none matches.
func (s *Store) findID(ctx context.Context, m *model.Media) (int64, error) {
	cs := []candidate{{m.PlexGUID != "", `SELECT id FROM media WHERE plex_guid=?`, []any{m.PlexGUID}}}
	switch m.Kind {
	case model.Track:
		cs = append(cs,
			candidate{m.IDs.MBID != "", `SELECT id FROM media WHERE kind='track' AND mbid=? LIMIT 1`, []any{m.IDs.MBID}},
			candidate{m.Title != "", `SELECT id FROM media WHERE kind='track' AND show_title IS ? AND album IS ? AND title=? LIMIT 1`, []any{ns(m.ShowTitle), ns(m.Album), m.Title}},
		)
	case model.Movie:
		cs = append(cs,
			candidate{m.IDs.IMDB != "", `SELECT id FROM media WHERE kind='movie' AND imdb=? LIMIT 1`, []any{m.IDs.IMDB}},
			candidate{m.IDs.TMDB != 0, `SELECT id FROM media WHERE kind='movie' AND tmdb=? LIMIT 1`, []any{m.IDs.TMDB}},
			candidate{m.IDs.Trakt != 0, `SELECT id FROM media WHERE kind='movie' AND trakt=? LIMIT 1`, []any{m.IDs.Trakt}},
			candidate{m.IDs.Empty() && m.Title != "", `SELECT id FROM media WHERE kind='movie' AND title=? AND COALESCE(year,0)=? LIMIT 1`, []any{m.Title, m.Year}},
		)
	default:
		se := func(col string, v any) candidate {
			return candidate{true, `SELECT id FROM media WHERE kind='episode' AND ` + col + `=? AND season=? AND episode=? LIMIT 1`, []any{v, m.Season, m.Episode}}
		}
		// Episode 0 means "number unknown" (streaming exports give only a title),
		// so such episodes are matched by title instead of number.
		if m.Episode == 0 {
			se = func(col string, v any) candidate {
				return candidate{true, `SELECT id FROM media WHERE kind='episode' AND ` + col + `=? AND season=? AND episode=0 AND title=? LIMIT 1`, []any{v, m.Season, m.Title}}
			}
		}
		byID := []candidate{
			candidate{m.IDs.TVDB != 0, `SELECT id FROM media WHERE kind='episode' AND tvdb=? LIMIT 1`, []any{m.IDs.TVDB}},
			candidate{m.IDs.IMDB != "", `SELECT id FROM media WHERE kind='episode' AND imdb=? LIMIT 1`, []any{m.IDs.IMDB}},
			candidate{m.IDs.TMDB != 0, `SELECT id FROM media WHERE kind='episode' AND tmdb=? LIMIT 1`, []any{m.IDs.TMDB}},
			candidate{m.IDs.Trakt != 0, `SELECT id FROM media WHERE kind='episode' AND trakt=? LIMIT 1`, []any{m.IDs.Trakt}},
		}
		if m.Season == 0 { // two specials can share a number, never an id
			cs = append(cs, byID...)
		}
		if m.ShowIDs.TVDB != 0 {
			cs = append(cs, se("show_tvdb", m.ShowIDs.TVDB))
		}
		if m.ShowIDs.TMDB != 0 {
			cs = append(cs, se("show_tmdb", m.ShowIDs.TMDB))
		}
		if m.ShowIDs.IMDB != "" {
			cs = append(cs, se("show_imdb", m.ShowIDs.IMDB))
		}
		if m.ShowIDs.Trakt != 0 {
			cs = append(cs, se("show_trakt", m.ShowIDs.Trakt))
		}
		if m.Season != 0 {
			cs = append(cs, byID...)
		}
		cs = append(cs,
			// The same episode, imported by name before anything knew its ids.
			candidate{m.ShowTitle != "" && m.Title != "" && m.Episode != 0, `SELECT id FROM media WHERE kind='episode' AND show_title=? AND season=? AND episode=? AND title=?
				AND imdb IS NULL AND tmdb IS NULL AND tvdb IS NULL AND trakt IS NULL AND plex_guid IS NULL LIMIT 1`, []any{m.ShowTitle, m.Season, m.Episode, m.Title}},
			candidate{m.IDs.Empty() && m.ShowIDs.Empty() && m.ShowTitle != "" && m.Episode != 0, `SELECT id FROM media WHERE kind='episode' AND show_title=? AND season=? AND episode=? LIMIT 1`, []any{m.ShowTitle, m.Season, m.Episode}},
			candidate{m.IDs.Empty() && m.ShowIDs.Empty() && m.ShowTitle != "" && m.Episode == 0, `SELECT id FROM media WHERE kind='episode' AND show_title=? AND season=? AND episode=0 AND title=? LIMIT 1`, []any{m.ShowTitle, m.Season, m.Title}},
		)
	}
	for _, c := range cs {
		if !c.ok {
			continue
		}
		var id int64
		err := s.q(ctx).QueryRowContext(ctx, c.q, c.args...).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if other, err := s.otherSpecial(ctx, m, id); err != nil {
			return 0, err
		} else if other {
			continue
		}
		return id, nil
	}
	return 0, nil
}

// otherSpecial says whether a row found for a special is really another one.
// Specials get renumbered, so a new one can have the number of one watched
// years ago; their own ids tell them apart.
func (s *Store) otherSpecial(ctx context.Context, m *model.Media, id int64) (bool, error) {
	if m.Kind != model.Episode || m.Season != 0 || m.IDs.Empty() {
		return false, nil
	}
	row, err := s.GetMedia(ctx, id)
	if err != nil || m.IDs.Differs(row.IDs) {
		return err == nil, err
	}
	return row.IDs.Empty() && row.PlexGUID == "" && s.PlayedBeforeAiring(ctx, id, m.Aired), nil
}

// PlayedBeforeAiring reports whether every play of a title is from well before
// the given day: an entry with no ids of its own is then an older special that
// had the number first.
func (s *Store) PlayedBeforeAiring(ctx context.Context, id int64, aired string) bool {
	if aired == "" {
		return false
	}
	var last int64
	err := s.q(ctx).QueryRowContext(ctx, `SELECT COALESCE(MAX(watched_at),0) FROM plays WHERE media_id=?`, id).Scan(&last)
	return err == nil && model.BeforeAiring(last, aired)
}

var numberTitle = regexp.MustCompile(`^Episode \d+$`)

// FindMedia returns the stored media matching m, if any.
func (s *Store) FindMedia(ctx context.Context, m model.Media) (model.Media, bool, error) {
	id, err := s.findID(ctx, &m)
	if err != nil || id == 0 {
		return model.Media{}, false, err
	}
	got, err := s.GetMedia(ctx, id)
	return got, err == nil, err
}

// UpsertMedia finds or creates m, fills in any newly known identifiers, and
// loads the merged row back into m (so m.ID is set).
func (s *Store) UpsertMedia(ctx context.Context, m *model.Media) error {
	if m.Kind != model.Movie && m.Kind != model.Episode && m.Kind != model.Track {
		return fmt.Errorf("unsupported media kind %q", m.Kind)
	}
	id, err := s.findID(ctx, m)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if m.Kind == model.Episode && m.Season == 0 && m.PlexGUID != "" { // still on another special it was once taken for
		if _, err := s.q(ctx).ExecContext(ctx, `UPDATE media SET plex_guid=NULL, plex_key=NULL WHERE plex_guid=? AND id<>?`, m.PlexGUID, id); err != nil {
			return err
		}
	}
	var before model.Media // the row as it was, to tell whether anything changed
	if id == 0 {
		res, err := s.q(ctx).ExecContext(ctx, `INSERT INTO media
			(kind,title,year,show_title,album,season,episode,duration_s,imdb,tmdb,tvdb,trakt,mbid,show_imdb,show_tmdb,show_tvdb,show_trakt,plex_guid,plex_key,updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			m.Kind, m.Title, ni(m.Year), ns(m.ShowTitle), ns(m.Album), epNum(m, m.Season), epNum(m, m.Episode), ni(m.DurationS),
			ns(m.IDs.IMDB), ni(m.IDs.TMDB), ni(m.IDs.TVDB), ni(m.IDs.Trakt), ns(m.IDs.MBID),
			ns(m.ShowIDs.IMDB), ni(m.ShowIDs.TMDB), ni(m.ShowIDs.TVDB), ni(m.ShowIDs.Trakt),
			ns(m.PlexGUID), ns(m.PlexKey), now)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
	} else {
		if before, err = s.GetMedia(ctx, id); err != nil {
			return err
		}
		args := []any{m.Title, ni(m.Year), ns(m.ShowTitle), ns(m.Album), ni(m.DurationS),
			ns(m.IDs.IMDB), ni(m.IDs.TMDB), ni(m.IDs.TVDB), ni(m.IDs.Trakt), ns(m.IDs.MBID),
			ns(m.ShowIDs.IMDB), ni(m.ShowIDs.TMDB), ni(m.ShowIDs.TVDB), ni(m.ShowIDs.Trakt),
			ns(m.PlexGUID), ns(m.PlexKey), now, id}
		const q = `UPDATE media SET
			title=COALESCE(NULLIF(title,''),?), year=COALESCE(year,?), show_title=COALESCE(show_title,?), album=COALESCE(album,?), duration_s=COALESCE(duration_s,?),
			imdb=COALESCE(imdb,?), tmdb=COALESCE(tmdb,?), tvdb=COALESCE(tvdb,?), trakt=COALESCE(trakt,?), mbid=COALESCE(mbid,?),
			show_imdb=COALESCE(show_imdb,?), show_tmdb=COALESCE(show_tmdb,?), show_tvdb=COALESCE(show_tvdb,?), show_trakt=COALESCE(show_trakt,?),
			plex_guid=COALESCE(plex_guid,?), plex_key=COALESCE(?,plex_key), updated_at=? WHERE id=?`
		_, err = s.q(ctx).ExecContext(ctx, q, args...)
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			args[14] = nil // plex guid already belongs to another row; keep this one as is
			_, err = s.q(ctx).ExecContext(ctx, q, args...)
		}
		if err != nil {
			return err
		}
	}
	// Imports name an episode "Episode 4" and give it the show's year. Plex
	// knows better.
	if m.Kind == model.Episode && m.PlexGUID != "" && before.ID != 0 && numberTitle.MatchString(before.Title) && m.Title != "" && !numberTitle.MatchString(m.Title) {
		if _, err := s.q(ctx).ExecContext(ctx, `UPDATE media SET title=?, year=COALESCE(?,year) WHERE id=?`, m.Title, ni(m.Year), id); err != nil {
			return err
		}
	}
	got, err := s.GetMedia(ctx, id)
	if err != nil {
		return err
	}
	if got != before {
		s.changed(ctx) // a new row, or new details: an import of known titles changes nothing
	}
	*m = got
	return nil
}

// ---------- plays ----------

// RecordPlay stores a completed play. It returns false if an equivalent play
// already exists (same item and user within the dedupe window).
//
// A daily show that numbers every broadcast the same, such as a morning news
// show listed as S2026E00, is watched once a day: however many hours of it
// are played, and in how many sittings, it counts as one watch that day.
func (s *Store) RecordPlay(ctx context.Context, mediaID int64, user string, at time.Time, source, player string, private bool) (bool, error) {
	return s.RecordPlayOn(ctx, mediaID, user, at, source, player, "", private)
}

// RecordPlayOn is RecordPlay with the player app as well (e.g. "Plezy"), when
// the source knows it.
func (s *Store) RecordPlayOn(ctx context.Context, mediaID int64, user string, at time.Time, source, player, product string, private bool) (bool, error) {
	user = s.canonical(ctx, user) // a name combined into another records as that one
	ts := at.Unix()
	from, to := ts-dedupeWindow, ts+dedupeWindow
	if s.isDailyShow(ctx, mediaID) {
		day := at.In(time.Local)
		start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
		from, to = start.Unix(), start.AddDate(0, 0, 1).Unix()-1
	}
	if source != ManualSource && s.wasRemoved(ctx, mediaID, user, from, to) {
		return false, nil // removed from history on purpose: an import doesn't bring it back
	}
	var x int
	err := s.q(ctx).QueryRowContext(ctx, `SELECT 1 FROM plays WHERE media_id=? AND user=? AND watched_at BETWEEN ? AND ? LIMIT 1`,
		mediaID, user, from, to).Scan(&x)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	res, err := s.q(ctx).ExecContext(ctx, `INSERT OR IGNORE INTO plays(media_id,user,watched_at,source,player,product,private) VALUES(?,?,?,?,?,?,?)`,
		mediaID, user, ts, source, ns(player), ns(product), private)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.changed(ctx)
	}
	return n > 0, nil
}

// isDailyShow says whether an episode is numbered by year with no episode
// number (S2026E00): each day's broadcast is then a new one, not a rewatch.
func (s *Store) isDailyShow(ctx context.Context, mediaID int64) bool {
	var season, episode sql.NullInt64
	var kind string
	if s.q(ctx).QueryRowContext(ctx, `SELECT kind, season, episode FROM media WHERE id=?`, mediaID).Scan(&kind, &season, &episode) != nil {
		return false
	}
	return kind == "episode" && season.Int64 >= 1900 && episode.Int64 == 0
}

type PlayRow struct {
	ID        int64       `json:"id"`
	WatchedAt int64       `json:"watched_at"`
	User      string      `json:"user"`
	Source    string      `json:"source"`
	Player    string      `json:"player,omitempty"`
	Product   string      `json:"product,omitempty"` // the player app, e.g. "Plezy"
	Private   bool        `json:"private,omitempty"`
	Media     model.Media `json:"media"`
}

const playCols = `p.id, p.watched_at, p.user, p.source, COALESCE(p.player,''), COALESCE(p.product,''), p.private, ` + mediaCols

func scanPlays(rows *sql.Rows) ([]PlayRow, error) {
	defer rows.Close()
	var out []PlayRow
	for rows.Next() {
		var p PlayRow
		dest := append([]any{&p.ID, &p.WatchedAt, &p.User, &p.Source, &p.Player, &p.Product, &p.Private}, mediaDest(&p.Media)...)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type HistoryQuery struct {
	User, Kind, Search string
	BeforeTS, BeforeID int64
	Limit              int
	Hidden             []string // Plex libraries whose plays to leave out
}

// libraryShown keeps a title the archive doesn't know, or one that is in at
// least one Plex library not hidden (both arguments: the hidden ids as JSON).
const libraryShown = `(m.plex_guid IS NULL
	OR NOT EXISTS (SELECT 1 FROM plex_items pi WHERE pi.guid = m.plex_guid AND pi.section_id IN (SELECT value FROM json_each(?)))
	OR EXISTS (SELECT 1 FROM plex_items pi WHERE pi.guid = m.plex_guid AND pi.section_id NOT IN (SELECT value FROM json_each(?))))`

// History returns plays newest first, using keyset pagination so it stays
// fast no matter how deep into the decades you page.
func (s *Store) History(ctx context.Context, q HistoryQuery) ([]PlayRow, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 50
	}
	// Only the filters in use go into the query, so SQLite can pick an index
	// for them (a person's plays, say) instead of reading every play.
	var where []string
	var args []any
	if q.BeforeTS != 0 {
		where = append(where, `(p.watched_at < ? OR (p.watched_at = ? AND p.id < ?))`)
		args = append(args, q.BeforeTS, q.BeforeTS, q.BeforeID)
	}
	if q.User != "" {
		where = append(where, `p.user = ?`)
		args = append(args, q.User)
	}
	if q.Kind != "" {
		where = append(where, `m.kind = ?`)
		args = append(args, q.Kind)
	}
	if q.Search != "" {
		like := "%" + q.Search + "%"
		where = append(where, `(m.title LIKE ? OR m.show_title LIKE ?)`)
		args = append(args, like, like)
	}
	if len(q.Hidden) > 0 {
		where = append(where, libraryShown)
		h := hiddenJSON(q.Hidden)
		args = append(args, h, h)
	}
	cond := ""
	if len(where) > 0 {
		cond = ` WHERE ` + strings.Join(where, ` AND `)
	}
	args = append(args, q.Limit)
	const order = ` ORDER BY p.watched_at DESC, p.id DESC`
	query := `SELECT ` + playCols + ` FROM plays p JOIN media m ON m.id = p.media_id` + cond + order + ` LIMIT ?`
	if s.historyFromTitles(ctx, q) {
		// Find the matching titles first, then their plays. CROSS JOIN keeps
		// SQLite to that order; only the ids are sorted.
		query = `SELECT ` + playCols + ` FROM plays p JOIN media m ON m.id = p.media_id
			WHERE p.id IN (SELECT p.id FROM media m CROSS JOIN plays p ON p.media_id = m.id` + cond + order + ` LIMIT ?)` + order
	}
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return scanPlays(rows)
}

// historyFromTitles says whether a history page is quicker to build from the
// matching titles than by walking plays newest first. Walking is right when
// matches are common. It is slow when they are rare: a search for one title,
// or movies among years of music, would read nearly every play to fill a page.
func (s *Store) historyFromTitles(ctx context.Context, q HistoryQuery) bool {
	if q.Search != "" {
		return true
	}
	if q.Kind == "" {
		return false
	}
	var titles, plays int64
	if err := s.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM media WHERE kind = ?), (SELECT COALESCE(MAX(id),0) FROM plays)`, q.Kind).
		Scan(&titles, &plays); err != nil {
		return false
	}
	// Walking reads about limit*plays/matches plays; going by title reads
	// every match. Titles of the kind stand in for its plays.
	return titles*titles < int64(q.Limit)*plays
}

// PlaysAfter returns a user's plays with id > afterID, oldest id first.
func (s *Store) PlaysAfter(ctx context.Context, user string, afterID int64, limit int) ([]PlayRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+playCols+`
		FROM plays p JOIN media m ON m.id = p.media_id
		WHERE p.user = ? AND p.id > ? ORDER BY p.id LIMIT ?`, user, afterID, limit)
	if err != nil {
		return nil, err
	}
	return scanPlays(rows)
}

// ExportPlays streams every play, oldest first.
func (s *Store) ExportPlays(ctx context.Context, fn func(PlayRow) error) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+playCols+`
		FROM plays p JOIN media m ON m.id = p.media_id ORDER BY p.watched_at, p.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p PlayRow
		dest := append([]any{&p.ID, &p.WatchedAt, &p.User, &p.Source, &p.Player, &p.Product, &p.Private}, mediaDest(&p.Media)...)
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
	}
	return rows.Err()
}

type NameCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
	Last  int64  `json:"last,omitempty"` // Users only: the person's latest play, unix seconds
}

// Users lists everyone with plays, most plays first. Callers must not change
// the result: it is shared (see genCache).
func (s *Store) Users(ctx context.Context) ([]NameCount, error) {
	s.usersOnce.Do(func() { s.usersSaved(ctx) })
	return s.usersC.get(ctx, s, func(ctx context.Context) ([]NameCount, error) {
		start := time.Now()
		rows, err := s.DB.QueryContext(ctx, `SELECT user, COUNT(*), MAX(watched_at) FROM plays GROUP BY user ORDER BY 2 DESC`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []NameCount
		for rows.Next() {
			var n NameCount
			if err := rows.Scan(&n.Name, &n.Count, &n.Last); err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if time.Since(start) > slowAnswer {
			s.saveUsers(ctx, out)
		}
		return out, nil
	})
}

// ---------- stats ----------
type YearCount struct {
	Year     int   `json:"year"`
	Plays    int64 `json:"plays"`
	Movies   int64 `json:"movies"`
	Episodes int64 `json:"episodes"`
	Tracks   int64 `json:"tracks"`
	Seconds  int64 `json:"seconds"`
}

type Stats struct {
	Plays         int64       `json:"plays"` // movies + episodes
	Movies        int64       `json:"movies"`
	Episodes      int64       `json:"episodes"`
	Shows         int64       `json:"shows"`
	Seconds       int64       `json:"seconds"` // time watched (video)
	Tracks        int64       `json:"tracks"`
	Artists       int64       `json:"artists"`
	ListenSeconds int64       `json:"listen_seconds"`
	ThisYear      int64       `json:"this_year"`
	Years         []YearCount `json:"years"`
	MaxYear       int64       `json:"-"`
	TopShows      []NameCount `json:"top_shows"`
	TopMovies     []NameCount `json:"top_movies"`
	TopArtists    []NameCount `json:"top_artists"`
	Rewatched     []NameCount `json:"rewatched"`
}

// Stats returns totals for one user (or everyone when user is empty). Results
// are cached until the next write to plays or media. Callers must not modify
// the returned value.
func (s *Store) Stats(ctx context.Context, user string) (*Stats, error) {
	gen, year := s.gen.Load(), time.Now().Year()
	s.statsMu.Lock()
	c, ok := s.statsCache[user]
	s.statsMu.Unlock()
	if ok && c.gen == gen && c.year == year {
		return c.st, nil
	}
	st, err := s.computeStats(ctx, user)
	if err != nil {
		return nil, err
	}
	s.statsMu.Lock()
	if s.statsCache == nil || len(s.statsCache) > 64 {
		s.statsCache = map[string]cachedStats{}
	}
	s.statsCache[user] = cachedStats{gen: gen, year: year, st: st}
	s.statsMu.Unlock()
	return st, nil
}

func (s *Store) computeStats(ctx context.Context, user string) (*Stats, error) {
	st := &Stats{}
	err := s.DB.QueryRowContext(ctx, forUser(`SELECT
		COALESCE(SUM(m.kind='movie'),0), COALESCE(SUM(m.kind='episode'),0), COALESCE(SUM(m.kind='track'),0),
		COALESCE(SUM(CASE WHEN m.kind!='track' THEN m.duration_s END),0),
		COALESCE(SUM(CASE WHEN m.kind='track' THEN m.duration_s END),0),
		COUNT(DISTINCT CASE WHEN m.kind='episode' THEN COALESCE(m.show_tvdb, m.show_tmdb, m.show_title) END),
		COUNT(DISTINCT CASE WHEN m.kind='track' THEN m.show_title END)
		FROM plays p JOIN media m ON m.id=p.media_id WHERE (?1='' OR p.user=?1)`, user), user).
		Scan(&st.Movies, &st.Episodes, &st.Tracks, &st.Seconds, &st.ListenSeconds, &st.Shows, &st.Artists)
	if err != nil {
		return nil, err
	}
	st.Plays = st.Movies + st.Episodes
	yearStart := time.Date(time.Now().Year(), 1, 1, 0, 0, 0, 0, time.Local).Unix()
	if err := s.DB.QueryRowContext(ctx, forUser(`SELECT COUNT(*) FROM plays p JOIN media m ON m.id=p.media_id
		WHERE p.watched_at >= ?2 AND m.kind!='track' AND (?1='' OR p.user=?1)`, user), user, yearStart).Scan(&st.ThisYear); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, forUser(`SELECT CAST(strftime('%Y', p.watched_at, 'unixepoch') AS INTEGER) y,
		COALESCE(SUM(m.kind='movie'),0), COALESCE(SUM(m.kind='episode'),0), COALESCE(SUM(m.kind='track'),0),
		COALESCE(SUM(CASE WHEN m.kind!='track' THEN m.duration_s END),0)
		FROM plays p JOIN media m ON m.id=p.media_id WHERE (?1='' OR p.user=?1) GROUP BY y ORDER BY y DESC`, user), user)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var y YearCount
		if err := rows.Scan(&y.Year, &y.Movies, &y.Episodes, &y.Tracks, &y.Seconds); err != nil {
			rows.Close()
			return nil, err
		}
		y.Plays = y.Movies + y.Episodes
		if y.Plays > st.MaxYear {
			st.MaxYear = y.Plays
		}
		st.Years = append(st.Years, y)
	}
	rows.Close()
	if st.TopShows, err = s.nameCounts(ctx, forUser(`SELECT MAX(m.show_title), COUNT(*) c FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='episode' AND COALESCE(TRIM(m.show_title),'')<>'' AND (?1='' OR p.user=?1)
		GROUP BY COALESCE(m.show_tvdb, m.show_tmdb, m.show_title) ORDER BY c DESC LIMIT 10`, user), user); err != nil {
		return nil, err
	}
	if st.TopMovies, err = s.nameCounts(ctx, forUser(`SELECT m.title || CASE WHEN m.year IS NULL THEN '' ELSE ' (' || m.year || ')' END, COUNT(*) c
		FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='movie' AND (?1='' OR p.user=?1) GROUP BY m.id ORDER BY c DESC, m.title LIMIT 10`, user), user); err != nil {
		return nil, err
	}
	if st.TopArtists, err = s.nameCounts(ctx, forUser(`SELECT m.show_title, COUNT(*) c FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='track' AND m.show_title IS NOT NULL AND (?1='' OR p.user=?1)
		GROUP BY m.show_title ORDER BY c DESC LIMIT 10`, user), user); err != nil {
		return nil, err
	}
	// Rewatches: video items played more than once by the same user.
	if st.Rewatched, err = s.nameCounts(ctx, forUser(`SELECT CASE WHEN m.kind='episode'
			THEN COALESCE(NULLIF(TRIM(m.show_title),''), m.title) || ' · S' || printf('%02d', m.season) || 'E' || printf('%02d', m.episode) ELSE m.title END, COUNT(*) c
		FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind!='track' AND NOT (m.kind='episode' AND COALESCE(m.season,0) >= 1900 AND COALESCE(m.episode,0) = 0)
		AND (?1='' OR p.user=?1) GROUP BY m.id, p.user HAVING c > 1 ORDER BY c DESC LIMIT 10`, user), user); err != nil {
		return nil, err
	}
	return st, nil
}

func (s *Store) nameCounts(ctx context.Context, q string, args ...any) ([]NameCount, error) {
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NameCount
	for rows.Next() {
		var n NameCount
		if err := rows.Scan(&n.Name, &n.Count); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ---------- ratings ----------

func (s *Store) SetRating(ctx context.Context, mediaID int64, user string, rating float64, at time.Time) error {
	return s.SetRatingFrom(ctx, mediaID, user, rating, at, "")
}

// SetRatingFrom stores a rating and where it came from. 0 removes it.
func (s *Store) SetRatingFrom(ctx context.Context, mediaID int64, user string, rating float64, at time.Time, source string) error {
	user = s.canonical(ctx, user)
	if rating <= 0 {
		_, err := s.q(ctx).ExecContext(ctx, `DELETE FROM ratings WHERE media_id=? AND user=?`, mediaID, user)
		return err
	}
	_, err := s.q(ctx).ExecContext(ctx, `INSERT INTO ratings(media_id,user,rating,rated_at,source) VALUES(?,?,?,?,?)
		ON CONFLICT(media_id,user) DO UPDATE SET rating=excluded.rating, rated_at=excluded.rated_at, source=excluded.source`,
		mediaID, user, rating, at.Unix(), ns(source))
	return err
}

// SetRatingKeepNewest stores an imported rating without replacing a newer
// one. With no date (at 0) it only fills in a title that has no rating yet.
func (s *Store) SetRatingKeepNewest(ctx context.Context, mediaID int64, user string, rating float64, at int64) error {
	return s.SetRatingKeepNewestFrom(ctx, mediaID, user, rating, at, "")
}

func (s *Store) SetRatingKeepNewestFrom(ctx context.Context, mediaID int64, user string, rating float64, at int64, source string) error {
	if rating <= 0 {
		return nil
	}
	if at == 0 {
		_, err := s.q(ctx).ExecContext(ctx, `INSERT OR IGNORE INTO ratings(media_id,user,rating,rated_at,source) VALUES(?,?,?,?,?)`,
			mediaID, user, rating, time.Now().Unix(), ns(source))
		return err
	}
	_, err := s.q(ctx).ExecContext(ctx, `INSERT INTO ratings(media_id,user,rating,rated_at,source) VALUES(?,?,?,?,?)
		ON CONFLICT(media_id,user) DO UPDATE SET rating=excluded.rating, rated_at=excluded.rated_at, source=excluded.source
		WHERE excluded.rated_at >= ratings.rated_at`, mediaID, user, rating, at, ns(source))
	return err
}

// Rating returns one person's rating of an item, 0 when there is none.
func (s *Store) Rating(ctx context.Context, mediaID int64, user string) float64 {
	var r float64
	_ = s.q(ctx).QueryRowContext(ctx, `SELECT rating FROM ratings WHERE media_id=? AND user=?`, mediaID, user).Scan(&r)
	return r
}

// OwnRating is one of a person's ratings with what is needed to find the
// same item in Plex.
type OwnRating struct {
	Media  model.Media
	Rating float64
}

// RatingsOf returns a person's movie and episode ratings.
func (s *Store) RatingsOf(ctx context.Context, user string) ([]OwnRating, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.rating, `+mediaCols+` FROM ratings r JOIN media m ON m.id=r.media_id
		WHERE r.user=? AND m.kind IN ('movie','episode') ORDER BY r.rated_at DESC`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OwnRating
	for rows.Next() {
		var o OwnRating
		if err := rows.Scan(append([]any{&o.Rating}, mediaDest(&o.Media)...)...); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ---------- playback sessions ----------

type Session struct {
	Key       string
	MediaID   int64
	User      string
	State     string
	Progress  float64
	Scrobbled bool
	UpdatedAt time.Time
	Player    string
	Source    string
	Product   string // the player app, e.g. "Plezy"
}

func (s *Store) GetSession(ctx context.Context, key string) (*Session, error) {
	var ss Session
	var upd int64
	err := s.q(ctx).QueryRowContext(ctx, `SELECT key, media_id, user, state, progress, scrobbled, updated_at FROM sessions WHERE key=?`, key).
		Scan(&ss.Key, &ss.MediaID, &ss.User, &ss.State, &ss.Progress, &ss.Scrobbled, &upd)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ss.UpdatedAt = time.Unix(upd, 0)
	return &ss, nil
}

func (s *Store) PutSession(ctx context.Context, ss Session) error {
	_, err := s.q(ctx).ExecContext(ctx, `INSERT INTO sessions(key,media_id,user,state,progress,scrobbled,updated_at,player,source,product) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(key) DO UPDATE SET media_id=excluded.media_id, user=excluded.user, state=excluded.state,
		progress=excluded.progress, scrobbled=excluded.scrobbled, updated_at=excluded.updated_at,
		player=excluded.player, source=excluded.source, product=excluded.product`,
		ss.Key, ss.MediaID, ss.User, ss.State, ss.Progress, ss.Scrobbled, time.Now().Unix(), ns(ss.Player), ns(ss.Source), ns(ss.Product))
	return err
}

func (s *Store) DeleteSession(ctx context.Context, key string) error {
	_, err := s.q(ctx).ExecContext(ctx, `DELETE FROM sessions WHERE key=?`, key)
	return err
}

// ---------- outbox (durable per-service delivery queue) ----------

type OutboxRow struct {
	ID        int64
	Sink      string
	Action    string
	Payload   []byte
	Attempts  int
	NextAt    int64
	CreatedAt int64
}

// Enqueue adds a delivery. Inside InTx it is part of that transaction.
func (s *Store) Enqueue(ctx context.Context, sink, action string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	_, err = s.q(ctx).ExecContext(ctx, `INSERT INTO outbox(sink,action,payload,next_at,created_at) VALUES(?,?,?,?,?)`,
		sink, action, string(b), now, now)
	return err
}

// NextOutbox returns the oldest undelivered row for a sink (delivery is
// strictly ordered per sink), or nil.
func (s *Store) NextOutbox(ctx context.Context, sink string) (*OutboxRow, error) {
	var r OutboxRow
	var payload string
	err := s.DB.QueryRowContext(ctx, `SELECT id, sink, action, payload, attempts, next_at, created_at
		FROM outbox WHERE sink=? AND done_at IS NULL ORDER BY id LIMIT 1`, sink).
		Scan(&r.ID, &r.Sink, &r.Action, &payload, &r.Attempts, &r.NextAt, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Payload = []byte(payload)
	return &r, nil
}

func (s *Store) FinishOutbox(ctx context.Context, id int64, status, msg string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE outbox SET status=?, done_at=?, last_error=? WHERE id=?`,
		status, time.Now().Unix(), ns(msg), id)
	return err
}

// DropSends gives up on everything still queued, or failed, for a service
// that was removed.
func (s *Store) DropSends(ctx context.Context, sink string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE outbox SET status='dropped', done_at=?, last_error='this app was removed'
		WHERE sink=? AND (done_at IS NULL OR status='failed')`, time.Now().Unix(), sink)
	return err
}

// DropOrphanSends does the same for webhook addresses that are no longer
// there. They are known only by position, so a new address in the same place
// must not get the old one's plays.
func (s *Store) DropOrphanSends(ctx context.Context, configured []string) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT sink FROM outbox WHERE (sink LIKE 'relay-%' OR sink LIKE 'webhook-%') AND (done_at IS NULL OR status='failed')`)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil && !slices.Contains(configured, name) {
			gone = append(gone, name)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, name := range gone {
		if err := s.DropSends(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) RetryOutbox(ctx context.Context, id int64, attempts int, next time.Time, msg string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE outbox SET attempts=?, next_at=?, last_error=? WHERE id=?`,
		attempts, next.Unix(), msg, id)
	return err
}

// AddSkipped records one play a service can't accept. The same play is only
// counted once, however many times history is pushed.
func (s *Store) AddSkipped(ctx context.Context, sink string, ev model.Event, reason string) error {
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	_, err = s.q(ctx).ExecContext(ctx, `INSERT INTO outbox(sink,action,payload,status,next_at,created_at,done_at,last_error)
		SELECT ?,?,?,'skipped',?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM outbox WHERE sink=? AND status='skipped' AND payload=?)`,
		sink, ev.Action, string(b), now, now, now, reason, sink, string(b))
	return err
}

// ScrubOutboxErrors clears saved errors that quoted a malformed relay address,
// which may be a token.
func (s *Store) ScrubOutboxErrors(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE outbox SET last_error=NULL WHERE last_error LIKE '%unsupported protocol scheme%'`)
	return err
}

func (s *Store) RetryFailed(ctx context.Context, sink string) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE outbox SET status='pending', done_at=NULL, attempts=0, next_at=? WHERE sink=? AND status='failed'`,
		time.Now().Unix(), sink)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type SinkStats struct {
	Pending   int64
	Failed    int64
	Skipped   int64
	Sent      int64
	LastOK    int64
	LastError string
}

func (s *Store) OutboxStats(ctx context.Context) (map[string]*SinkStats, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT sink, COALESCE(SUM(done_at IS NULL),0), COALESCE(SUM(status='failed'),0), COALESCE(SUM(status='skipped'),0),
		COALESCE(SUM(status='ok'),0), COALESCE(MAX(CASE WHEN status='ok' THEN done_at END),0) FROM outbox GROUP BY sink`)
	if err != nil {
		return nil, err
	}
	out := map[string]*SinkStats{}
	for rows.Next() {
		var name string
		st := &SinkStats{}
		if err := rows.Scan(&name, &st.Pending, &st.Failed, &st.Skipped, &st.Sent, &st.LastOK); err != nil {
			rows.Close()
			return nil, err
		}
		out[name] = st
	}
	rows.Close()
	for name, st := range out {
		_ = s.DB.QueryRowContext(ctx, `SELECT COALESCE(last_error,'') FROM outbox WHERE sink=? AND last_error IS NOT NULL AND status NOT IN ('skipped','dropped') ORDER BY id DESC LIMIT 1`, name).Scan(&st.LastError)
	}
	return out, nil
}

// Maintain prunes delivered queue rows and stale sessions, and lets SQLite
// refresh its query planner statistics.
func (s *Store) Maintain(ctx context.Context) error {
	now := time.Now()
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM outbox WHERE done_at IS NOT NULL AND status IN ('ok','dropped') AND done_at < ?`, now.Add(-30*24*time.Hour).Unix()); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE updated_at < ?`, now.Add(-24*time.Hour).Unix()); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `PRAGMA optimize`)
	return err
}

// ---------- tokens / kv ----------

type Token struct {
	Access    string
	Refresh   string
	ExpiresAt time.Time
}

func (s *Store) GetToken(ctx context.Context, sink string) (*Token, error) {
	var t Token
	var exp int64
	err := s.DB.QueryRowContext(ctx, `SELECT access, COALESCE(refresh,''), COALESCE(expires_at,0) FROM tokens WHERE sink=?`, sink).
		Scan(&t.Access, &t.Refresh, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if exp > 0 {
		t.ExpiresAt = time.Unix(exp, 0)
	}
	return &t, nil
}

func (s *Store) SetToken(ctx context.Context, sink string, t Token) error {
	var exp any
	if !t.ExpiresAt.IsZero() {
		exp = t.ExpiresAt.Unix()
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO tokens(sink,access,refresh,expires_at) VALUES(?,?,?,?)
		ON CONFLICT(sink) DO UPDATE SET access=excluded.access, refresh=excluded.refresh, expires_at=excluded.expires_at`,
		sink, t.Access, ns(t.Refresh), exp)
	return err
}

func (s *Store) DeleteToken(ctx context.Context, sink string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM tokens WHERE sink=?`, sink)
	return err
}

// EnsureSecret returns a stored random secret, generating it on first use.
func (s *Store) EnsureSecret(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT v FROM kv WHERE k=?`, key).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	v = hex.EncodeToString(b)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO kv(k,v) VALUES(?,?)`, key, v)
	return v, err
}

// ---------- backups ----------

// Backup writes a consistent, compacted copy of the database to
// <data>/backups and keeps only the newest `keep` copies.
func (s *Store) Backup(ctx context.Context, keep int) (string, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	dir := filepath.Join(s.dir, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	parts := s.BackupPartsChoice(ctx)
	name := filepath.Join(dir, "backtrackarr-"+time.Now().Format("20060102-150405")+partsSuffix(parts)+".db")
	tmp := name + ".partial"
	os.Remove(tmp)
	_, _ = s.DB.ExecContext(ctx, `PRAGMA optimize`) // keeps query plans good as tables grow
	if pw := s.archivePassword(ctx); pw != "" {
		out, err := s.backupStandard(ctx, strings.TrimSuffix(name, ".db")+".7z", pw, parts)
		if err != nil {
			return "", err
		}
		// It was opened and checked before it was kept.
		s.recordCheck(ctx, out, BackupCheck{At: time.Now().Unix(), OK: true})
		s.rotateBackups(ctx, keep)
		return out, nil
	}
	if s.enc != nil {
		out, err := s.backupSealed(ctx, strings.TrimSuffix(name, ".db")+".btbak", parts)
		if err != nil {
			return "", err
		}
		name = out
	} else {
		if _, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
			removeDBFiles(tmp)
			return "", errors.New("couldn't write the backup; check free disk space")
		}
		if err := trimRebuildable(ctx, tmp); err != nil {
			removeDBFiles(tmp)
			return "", err
		}
		if err := shapeSnapshot(ctx, tmp, parts); err != nil {
			removeDBFiles(tmp)
			return "", err
		}
		// A damaged snapshot must never rotate a good one out.
		if err := s.hooked("copy", func() error { return checkSnapshot(ctx, tmp) }); err != nil {
			removeDBFiles(tmp)
			return "", damagedCopy{fmt.Errorf("backup failed its integrity check: %w", err)}
		}
		if s.CompressBackups {
			err := zstdFile(tmp, name+".zst")
			removeDBFiles(tmp)
			if err != nil {
				return "", err
			}
			name += ".zst"
		} else if err := os.Rename(tmp, name); err != nil {
			return "", err
		}
	}
	// Open the finished file as a restore would. One that fails is not kept,
	// and never pushes a good one out.
	if c := s.VerifyBackup(ctx, name); !c.OK {
		os.Remove(name)
		s.forgetOldChecks(ctx)
		return "", damagedCopy{fmt.Errorf("the new backup failed its check, so it was not kept: %s", c.Problem)}
	}
	s.rotateBackups(ctx, keep)
	return name, nil
}

// backupSealed writes an encrypted backup to name: an ordinary copy of the
// database is made in a private folder, its rebuildable caches dropped, then
// compressed and sealed with the data key. The plain copy is wiped after.
func (s *Store) backupSealed(ctx context.Context, name string, parts []string) (string, error) {
	work, err := workDir(filepath.Dir(name))
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	plain := filepath.Join(work, archiveDB)
	defer wipeFile(plain)
	// "vfs=os" writes an ordinary file; without it the copy would inherit this
	// connection's encrypting layer, and encrypted pages don't compress.
	target, err := sqliteDSN(plain, nil, "vfs=os")
	if err != nil {
		return "", err
	}
	if _, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, target); err != nil {
		return "", errors.New("couldn't write the backup; check free disk space")
	}
	if err := trimRebuildable(ctx, plain); err != nil {
		return "", err
	}
	if err := shapeSnapshot(ctx, plain, parts); err != nil {
		return "", err
	}
	// A damaged snapshot must never rotate a good one out.
	if err := s.hooked("copy", func() error { return checkSnapshotKey(ctx, plain, nil) }); err != nil {
		return "", damagedCopy{fmt.Errorf("backup failed its integrity check: %w", err)}
	}
	if err := vault.SealCompressed(plain, name, s.enc.Vault, s.enc.Key); err != nil {
		return "", err
	}
	return name, nil
}

func (s *Store) recordCheck(ctx context.Context, path string, c BackupCheck) {
	if b, err := json.Marshal(c); err == nil {
		_ = s.SetKV(context.WithoutCancel(ctx), backupCheckPrefix+filepath.Base(path), string(b))
	}
}

// rotateBackups keeps the newest `keep` backups, whatever their format.
// The newest backup of everything is always kept too, so backing up only
// some parts never leaves the server with nothing to rebuild it from.
func (s *Store) rotateBackups(ctx context.Context, keep int) {
	if keep > 0 {
		files := s.backupPaths()
		newestFull := ""
		for _, f := range files {
			if partsFromName(f) == nil {
				newestFull = f
			}
		}
		extra := len(files) - keep
		for _, f := range files {
			if extra <= 0 {
				break
			}
			if f != newestFull && f != files[len(files)-1] {
				os.Remove(f)
				extra--
			}
		}
	}
	s.forgetOldChecks(ctx)
}

// checkSnapshot runs SQLite's integrity check on a finished backup.
func checkSnapshot(ctx context.Context, path string) error {
	return checkSnapshotKey(ctx, path, nil)
}

func checkSnapshotKey(ctx context.Context, path string, key []byte) error {
	dsn, err := sqliteDSN(path, key, "mode=ro")
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return errors.New("couldn't open the snapshot")
	}
	defer db.Close()
	var res string
	if err := db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return errors.New(res)
	}
	return nil
}

// oldDBNames are the database file names used by earlier names of the app.
var oldDBNames = []string{"backlottracker.db", "reelog.db"}

// migrateOldName moves a database created under one of the app's earlier
// names (with its WAL and shared-memory files) to the current name, so
// upgrading keeps all data. It does nothing if the new file already exists.
func migrateOldName(dir, path string) {
	if _, err := os.Stat(path); err == nil {
		return
	}
	for _, name := range oldDBNames {
		old := filepath.Join(dir, name)
		if _, err := os.Stat(old); err != nil {
			continue
		}
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if _, err := os.Stat(old + suffix); err == nil {
				_ = os.Rename(old+suffix, path+suffix)
			}
		}
		return
	}
}
