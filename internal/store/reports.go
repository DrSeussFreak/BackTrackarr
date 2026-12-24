package store

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Reports: plays and hours by person, library, title, device and time; the
// most and never watched; what was added; how streams were sent; storage.
// Everything leaves out the Plex libraries hidden from whoever asks, and
// one person's report counts only their plays.

// Stream modes, from Plex's sessions: the file sent as it is, put in a new
// container with the picture and sound unchanged, or converted.
const (
	StreamDirect    = "direct"
	StreamRepack    = "repack"
	StreamConverted = "converted"
)

func streamRank(m string) int {
	switch m {
	case StreamConverted:
		return 2
	case StreamRepack:
		return 1
	}
	return 0
}

// Stream is one Plex session as Now Playing saw it.
type Stream struct {
	Key     string // Plex's session id and the title's key: one row per play
	User    string
	GUID    string
	Kind    string
	Title   string
	Show    string
	Section string
	Player  string
	Product string
	Mode    string
}

// NoteStream records a live session. A session seen once as converted stays
// converted.
func (s *Store) NoteStream(ctx context.Context, st Stream) error {
	now := time.Now().Unix()
	_, err := s.q(ctx).ExecContext(ctx, `INSERT INTO plex_streams(key,user,guid,kind,title,show_title,section_id,player,product,mode,first_at,last_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(key) DO UPDATE SET last_at=excluded.last_at,
		mode=CASE WHEN ?13 > (CASE plex_streams.mode WHEN 'converted' THEN 2 WHEN 'repack' THEN 1 ELSE 0 END) THEN excluded.mode ELSE plex_streams.mode END`,
		st.Key, s.canonical(ctx, st.User), ns(st.GUID), st.Kind, st.Title, ns(st.Show), ns(st.Section), ns(st.Player), ns(st.Product), st.Mode, now, now, streamRank(st.Mode))
	return err
}

// ReportQuery is what a report covers: one person ("" for everyone shown),
// plays from From up to (not including) To, Unix seconds.
type ReportQuery struct {
	User     string
	From, To int64
	Hidden   []string // Plex library ids hidden from whoever asks
	Visible  []string // with User "", only these people (nil: everyone)
	Loc      *time.Location
	TopLimit int
	Step     func(name string) // told as each part ends, to time them (may be nil)
}

type ReportRow struct {
	Name    string  `json:"name"`
	Section string  `json:"section,omitempty"` // a Plex library id: apps leave out libraries they hide
	Plays   int     `json:"plays"`
	Hours   float64 `json:"hours"`
}

type ReportTitle struct {
	Title   string  `json:"title"`
	Year    int     `json:"year,omitempty"`
	Kind    string  `json:"kind"`
	Section string  `json:"section,omitempty"`
	Plays   int     `json:"plays"`
	Hours   float64 `json:"hours"`
	People  int     `json:"people"`
}

type ReportItem struct {
	Title   string `json:"title"`
	Year    int    `json:"year,omitempty"`
	Kind    string `json:"kind"`
	Library string `json:"library"`
	Section string `json:"section,omitempty"`
	Added   int64  `json:"added,omitempty"`
	Count   int    `json:"count,omitempty"` // episodes, for a show
}

type ReportDay struct {
	Day   string  `json:"day"`
	Plays int     `json:"plays"`
	Hours float64 `json:"hours"`
}

type Report struct {
	Plays     int           `json:"plays"`
	Hours     float64       `json:"hours"`
	Titles    int           `json:"titles"`
	People    []ReportRow   `json:"people"`
	Libraries []ReportRow   `json:"libraries"`
	Devices   []ReportRow   `json:"devices"`
	Apps      []ReportRow   `json:"apps"`
	Kinds     []ReportRow   `json:"kinds"`
	Days      []ReportDay   `json:"days"`
	Hours24   [24]int       `json:"byHour"`
	Weekdays  [7]int        `json:"byWeekday"` // Sunday first
	Top       []ReportTitle `json:"top"`
	Streams   []ReportRow   `json:"streams"` // by mode
	StreamsBy []StreamsBy   `json:"streamsByPerson"`
	Added     AddedReport   `json:"added"`
	Never     NeverReport   `json:"never"`
}

type StreamsBy struct {
	Name      string `json:"name"`
	Direct    int    `json:"direct"`
	Repack    int    `json:"repack"`
	Converted int    `json:"converted"`
}

type AddedReport struct {
	Movies    int          `json:"movies"`
	Episodes  int          `json:"episodes"`
	Tracks    int          `json:"tracks"`
	Libraries []ReportRow  `json:"libraries"` // Plays holds the count here
	Recent    []ReportItem `json:"recent"`
}

type NeverReport struct {
	Movies int          `json:"movies"`
	Shows  int          `json:"shows"`
	Items  []ReportItem `json:"items"` // the longest waiting first
}

// libraryNames is each Plex library's name by id.
func (s *Store) libraryNames(ctx context.Context) map[string]string {
	out := map[string]string{}
	libs, _ := s.PlexLibraries(ctx)
	for _, l := range libs {
		out[l.ID] = l.Title
	}
	return out
}

// guidLibraries lists the libraries that hold each title (by Plex guid),
// in order of id, kept a few minutes.
var guidLibs = struct {
	sync.Mutex
	at time.Time
	st *Store
	m  map[string][]string
}{}

// guidLibrariesSQL reads only the plex_items_report index. Finding each guid
// through its own index opened every item, and its whole Plex record with it:
// 47 seconds on a large library.
const guidLibrariesSQL = `SELECT DISTINCT guid, section_id FROM plex_items INDEXED BY plex_items_report
	WHERE guid IS NOT NULL AND section_id IS NOT NULL AND deleted_at IS NULL`

func (s *Store) guidLibraries(ctx context.Context) map[string][]string {
	guidLibs.Lock()
	defer guidLibs.Unlock()
	if guidLibs.st == s && time.Since(guidLibs.at) < 5*time.Minute {
		return guidLibs.m
	}
	m := map[string][]string{}
	rows, err := s.DB.QueryContext(ctx, guidLibrariesSQL)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var g, sid string
			if rows.Scan(&g, &sid) == nil {
				m[g] = append(m[g], sid)
			}
		}
	}
	for _, l := range m {
		sort.Strings(l)
	}
	guidLibs.st, guidLibs.at, guidLibs.m = s, time.Now(), m
	return m
}

// placed picks the library a play is counted under: the first that isn't
// hidden. gone is true when every library holding the title is hidden. A
// title the archive doesn't place stays shown, as in the history.
func placed(libs []string, hide map[string]bool) (sid string, gone bool) {
	for _, l := range libs {
		if !hide[l] {
			return l, false
		}
	}
	return "", len(libs) > 0
}

func hidden(ids []string) map[string]bool {
	m := map[string]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func round1(h float64) float64 { return float64(int64(h*10+0.5)) / 10 }

type tally struct {
	section string
	plays   int
	secs    int64
}

func rows(m map[string]*tally, limit int) []ReportRow {
	out := make([]ReportRow, 0, len(m))
	for k, t := range m {
		out = append(out, ReportRow{Name: k, Section: t.section, Plays: t.plays, Hours: round1(float64(t.secs) / 3600)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Plays != out[j].Plays {
			return out[i].Plays > out[j].Plays
		}
		return out[i].Name < out[j].Name
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func add(m map[string]*tally, k, section string, secs int64) {
	t := m[k]
	if t == nil {
		t = &tally{section: section}
		m[k] = t
	}
	t.plays++
	t.secs += secs
}

// Report works out one report.
func (s *Store) Report(ctx context.Context, q ReportQuery) (*Report, error) {
	if q.Loc == nil {
		q.Loc = time.Local
	}
	if q.TopLimit <= 0 {
		q.TopLimit = 25
	}
	hide := hidden(q.Hidden)
	visible := map[string]bool{}
	for _, v := range q.Visible {
		visible[strings.ToLower(v)] = true
	}
	shown := func(user string) bool {
		if q.User != "" {
			return strings.EqualFold(user, q.User)
		}
		return q.Visible == nil || visible[strings.ToLower(user)]
	}
	step := q.Step
	if step == nil {
		step = func(string) {}
	}
	names := s.libraryNames(ctx)
	step("libraries")
	libOf := s.guidLibraries(ctx)
	step("placing")

	rs, err := s.DB.QueryContext(ctx, `SELECT p.watched_at, p.user, COALESCE(p.player,''), COALESCE(p.product,''), m.kind, m.title,
		COALESCE(m.year,0), COALESCE(m.show_title,''), COALESCE(m.duration_s,0), COALESCE(m.plex_guid,''), m.id
		FROM plays p JOIN media m ON m.id=p.media_id
		WHERE p.watched_at >= ? AND p.watched_at < ? AND (?3='' OR p.user=?3) ORDER BY p.watched_at`, q.From, q.To, q.User)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	r := &Report{}
	people, libs, devices, apps, kinds := map[string]*tally{}, map[string]*tally{}, map[string]*tally{}, map[string]*tally{}, map[string]*tally{}
	days := map[string]*ReportDay{}
	type topKey struct {
		kind, title string
		year        int
	}
	top := map[topKey]*ReportTitle{}
	topPeople := map[topKey]map[string]bool{}
	var secs int64
	for rs.Next() {
		var at, dur, id int64
		var user, player, product, kind, title, show, guid string
		var year int
		if err := rs.Scan(&at, &user, &player, &product, &kind, &title, &year, &show, &dur, &guid, &id); err != nil {
			return nil, err
		}
		if !shown(user) {
			continue
		}
		sid, gone := placed(libOf[guid], hide)
		if gone {
			continue
		}
		r.Plays++
		secs += dur
		add(people, user, "", dur)
		lib := names[sid]
		if lib == "" {
			lib = "Not in a library now"
			sid = ""
		}
		add(libs, lib, sid, dur)
		dev := player
		if dev == "" {
			dev = product
		}
		if dev == "" {
			dev = "Unknown"
		}
		add(devices, dev, "", dur)
		if product != "" {
			add(apps, product, "", dur)
		}
		add(kinds, map[string]string{"movie": "Movies", "episode": "TV episodes", "track": "Music"}[kind], "", dur)
		t := time.Unix(at, 0).In(q.Loc)
		r.Hours24[t.Hour()]++
		r.Weekdays[t.Weekday()]++
		dk := t.Format("2006-01-02")
		d := days[dk]
		if d == nil {
			d = &ReportDay{Day: dk}
			days[dk] = d
		}
		d.Plays++
		d.Hours += float64(dur) / 3600
		k := topKey{kind, title, year}
		switch kind {
		case "episode":
			k = topKey{"show", show, 0}
		case "track":
			k = topKey{"artist", show, 0}
		}
		if k.title == "" {
			continue
		}
		tt := top[k]
		if tt == nil {
			tt = &ReportTitle{Title: k.title, Year: k.year, Kind: k.kind, Section: sid}
			top[k] = tt
			topPeople[k] = map[string]bool{}
		}
		tt.Plays++
		tt.Hours += float64(dur) / 3600
		topPeople[k][strings.ToLower(user)] = true
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	r.Hours = round1(float64(secs) / 3600)
	r.Titles = len(top)
	r.People = rows(people, 0)
	r.Libraries = rows(libs, 0)
	r.Devices = rows(devices, 15)
	r.Apps = rows(apps, 15)
	r.Kinds = rows(kinds, 0)
	r.Days = make([]ReportDay, 0, len(days))
	for _, d := range days {
		d.Hours = round1(d.Hours)
		r.Days = append(r.Days, *d)
	}
	sort.Slice(r.Days, func(i, j int) bool { return r.Days[i].Day < r.Days[j].Day })
	r.Top = make([]ReportTitle, 0, len(top))
	for k, t := range top {
		t.Hours = round1(t.Hours)
		t.People = len(topPeople[k])
		r.Top = append(r.Top, *t)
	}
	sort.Slice(r.Top, func(i, j int) bool {
		if r.Top[i].Plays != r.Top[j].Plays {
			return r.Top[i].Plays > r.Top[j].Plays
		}
		return r.Top[i].Title < r.Top[j].Title
	})
	if len(r.Top) > q.TopLimit {
		r.Top = r.Top[:q.TopLimit]
	}
	step("plays")
	if err := s.reportStreams(ctx, q, shown, hide, r); err != nil {
		return nil, err
	}
	step("streams")
	if err := s.reportAdded(ctx, q, hide, names, r); err != nil {
		return nil, err
	}
	step("added")
	if err := s.reportNever(ctx, q, hide, names, r); err != nil {
		return nil, err
	}
	step("never")
	return r, nil
}

func (s *Store) reportStreams(ctx context.Context, q ReportQuery, shown func(string) bool, hide map[string]bool, r *Report) error {
	rs, err := s.DB.QueryContext(ctx, `SELECT user, mode, COALESCE(section_id,'') FROM plex_streams
		WHERE first_at >= ? AND first_at < ? AND (?3='' OR user=?3 COLLATE NOCASE)`, q.From, q.To, q.User)
	if err != nil {
		return err
	}
	defer rs.Close()
	modes := map[string]*tally{}
	by := map[string]*StreamsBy{}
	for rs.Next() {
		var user, mode, sid string
		if err := rs.Scan(&user, &mode, &sid); err != nil {
			return err
		}
		if !shown(user) || hide[sid] {
			continue
		}
		add(modes, mode, "", 0)
		b := by[user]
		if b == nil {
			b = &StreamsBy{Name: user}
			by[user] = b
		}
		switch mode {
		case StreamConverted:
			b.Converted++
		case StreamRepack:
			b.Repack++
		default:
			b.Direct++
		}
	}
	r.Streams = rows(modes, 0)
	r.StreamsBy = make([]StreamsBy, 0, len(by))
	for _, b := range by {
		r.StreamsBy = append(r.StreamsBy, *b)
	}
	sort.Slice(r.StreamsBy, func(i, j int) bool {
		a, b := r.StreamsBy[i], r.StreamsBy[j]
		if a.Direct+a.Repack+a.Converted != b.Direct+b.Repack+b.Converted {
			return a.Direct+a.Repack+a.Converted > b.Direct+b.Repack+b.Converted
		}
		return a.Name < b.Name
	})
	return rs.Err()
}

func (s *Store) reportAdded(ctx context.Context, q ReportQuery, hide map[string]bool, names map[string]string, r *Report) error {
	rs, err := s.DB.QueryContext(ctx, `SELECT type, COALESCE(section_id,''), COUNT(*) FROM plex_items
		WHERE deleted_at IS NULL AND type IN ('movie','episode','track') AND added_at >= ? AND added_at < ?
		GROUP BY type, section_id`, q.From, q.To)
	if err != nil {
		return err
	}
	libs := map[string]*tally{}
	for rs.Next() {
		var typ, sid string
		var n int
		if err := rs.Scan(&typ, &sid, &n); err != nil {
			rs.Close()
			return err
		}
		if hide[sid] {
			continue
		}
		switch typ {
		case "movie":
			r.Added.Movies += n
		case "episode":
			r.Added.Episodes += n
		case "track":
			r.Added.Tracks += n
		}
		name := names[sid]
		if name == "" {
			name = "Library " + sid
		}
		if libs[name] == nil {
			libs[name] = &tally{section: sid}
		}
		libs[name].plays += n
	}
	rs.Close()
	r.Added.Libraries = rows(libs, 0)
	// The newest: movies one by one, episodes by show.
	rs, err = s.DB.QueryContext(ctx, `SELECT CASE WHEN type='episode' THEN COALESCE(grandparent_title,'') ELSE COALESCE(title,'') END AS t,
		CASE WHEN type='episode' THEN 0 ELSE COALESCE(year,0) END, type, MIN(COALESCE(section_id,'')), MAX(added_at), COUNT(*)
		FROM plex_items WHERE deleted_at IS NULL AND type IN ('movie','episode') AND added_at >= ? AND added_at < ?
		GROUP BY t, type, 2 ORDER BY MAX(added_at) DESC LIMIT 200`, q.From, q.To)
	if err != nil {
		return err
	}
	defer rs.Close()
	r.Added.Recent = []ReportItem{}
	for rs.Next() {
		var it ReportItem
		if err := rs.Scan(&it.Title, &it.Year, &it.Kind, &it.Section, &it.Added, &it.Count); err != nil {
			return err
		}
		if hide[it.Section] || it.Title == "" || len(r.Added.Recent) >= 40 {
			continue
		}
		if it.Kind == "episode" {
			it.Kind = "show"
		} else {
			it.Count = 0
		}
		it.Library = names[it.Section]
		r.Added.Recent = append(r.Added.Recent, it)
	}
	return rs.Err()
}

// reportNever: movies and shows in Plex nobody (or this person) has ever
// played, the longest waiting first. Not limited to the dates.
// played is what has a play: films by Plex guid, shows by title.
type played struct{ films, shows map[string]bool }

// playedSQL lists the films and episodes with a play by anyone. It reads the
// titles in the order they are stored, and the plays index beside them in the
// same order: going by kind jumped all over the table, 40 seconds on a slow
// disk.
const playedSQL = `SELECT m.kind, COALESCE(m.plex_guid,''), COALESCE(m.show_title,'') FROM media m NOT INDEXED
	WHERE m.kind IN ('movie','episode') AND EXISTS (SELECT 1 FROM plays p WHERE p.media_id=m.id)`

// playedByOneSQL is the same for one person, from that person's own plays:
// far fewer titles to look up than everything in the history.
const playedByOneSQL = `SELECT m.kind, COALESCE(m.plex_guid,''), COALESCE(m.show_title,'') FROM media m
	WHERE m.id IN (SELECT DISTINCT p.media_id FROM plays p INDEXED BY plays_user_media WHERE p.user=?1) AND m.kind IN ('movie','episode')`

// playedTitles is what user ("": anyone) has played, kept until plays change
// (gencache.go): working it out took 4 to 9 seconds on a long history, and
// every report asked for it. Callers must not change the result.
func (s *Store) playedTitles(ctx context.Context, user string) (*played, error) {
	s.playedMu.Lock()
	if s.playedC == nil {
		s.playedC = map[string]*genCache[*played]{}
	}
	c := s.playedC[user]
	if c == nil {
		c = &genCache[*played]{}
		s.playedC[user] = c
	}
	s.playedMu.Unlock()
	return c.get(ctx, s, func(ctx context.Context) (*played, error) {
		out := &played{films: map[string]bool{}, shows: map[string]bool{}}
		q, args := playedSQL, []any{}
		if user != "" {
			q, args = playedByOneSQL, []any{user}
		}
		ws, err := s.DB.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer ws.Close()
		for ws.Next() {
			var kind, guid, show string
			if err := ws.Scan(&kind, &guid, &show); err != nil {
				return nil, err
			}
			if kind == "movie" {
				if guid != "" {
					out.films[guid] = true
				}
			} else if show != "" {
				out.shows[show] = true
			}
		}
		return out, ws.Err()
	})
}

// WarmReports works out, ahead of the first report, what takes reading the
// whole history or library.
func (s *Store) WarmReports(ctx context.Context) {
	_, _ = s.playedTitles(ctx, "")
	s.guidLibraries(ctx)
}

// neverItemsSQL is every film and show in the libraries, read from the
// plex_items_report index alone.
const neverItemsSQL = `SELECT pi.type, COALESCE(pi.title,''), COALESCE(pi.year,0), COALESCE(pi.section_id,''), COALESCE(pi.added_at,0), COALESCE(pi.guid,'')
	FROM plex_items pi INDEXED BY plex_items_report WHERE pi.deleted_at IS NULL AND pi.title IS NOT NULL AND pi.type IN ('movie','show')
	ORDER BY pi.added_at, pi.title`

func (s *Store) reportNever(ctx context.Context, q ReportQuery, hide map[string]bool, names map[string]string, r *Report) error {
	seen0, err := s.playedTitles(ctx, q.User)
	if err != nil {
		return err
	}
	seenFilm, seenShow := seen0.films, seen0.shows
	rs, err := s.DB.QueryContext(ctx, neverItemsSQL)
	if err != nil {
		return err
	}
	defer rs.Close()
	r.Never.Items = []ReportItem{}
	seen := map[string]bool{}
	for rs.Next() {
		var it ReportItem
		var guid string
		if err := rs.Scan(&it.Kind, &it.Title, &it.Year, &it.Section, &it.Added, &guid); err != nil {
			return err
		}
		if it.Kind == "movie" && seenFilm[guid] || it.Kind == "show" && seenShow[it.Title] {
			continue
		}
		if hide[it.Section] {
			continue
		}
		k := it.Kind + "|" + strings.ToLower(it.Title) + "|" + strconv.Itoa(it.Year)
		if seen[k] {
			continue // the same title in two libraries
		}
		seen[k] = true
		if it.Kind == "movie" {
			r.Never.Movies++
		} else {
			r.Never.Shows++
		}
		if len(r.Never.Items) < 100 {
			it.Library = names[it.Section]
			r.Never.Items = append(r.Never.Items, it)
		}
	}
	return rs.Err()
}

// ---------- storage ----------

// StorageRow is the room one library, or one quality, takes.
type StorageRow struct {
	Name    string `json:"name"`
	Section string `json:"section,omitempty"`
	Bytes   int64  `json:"bytes"`
	Files   int    `json:"files"`
}

// Storage is the room taken, from the file sizes Plex lists for each title.
type Storage struct {
	At        int64        `json:"at"`
	Bytes     int64        `json:"bytes"`
	Files     int          `json:"files"`
	Libraries []StorageRow `json:"libraries"`
	Qualities []StorageRow `json:"qualities"`
}

type storageCell struct {
	section, quality string
}

var storageMemo = struct {
	sync.Mutex
	st      *Store
	at      time.Time
	cells   map[storageCell]*StorageRow
	running bool
}{}

// StorageNow is the last storage worked out, at most an hour old. ready is
// false the first time: it is being worked out in the background.
func (s *Store) StorageNow(ctx context.Context, hiddenIDs []string) (st *Storage, ready bool) {
	storageMemo.Lock()
	fresh := storageMemo.st == s && storageMemo.cells != nil
	stale := !fresh || time.Since(storageMemo.at) > time.Hour
	if stale && !storageMemo.running {
		storageMemo.running = true
		go func() {
			cells, err := s.storageCells(context.Background())
			storageMemo.Lock()
			defer storageMemo.Unlock()
			storageMemo.running = false
			if err == nil {
				storageMemo.st, storageMemo.at, storageMemo.cells = s, time.Now(), cells
			}
		}()
	}
	if !fresh {
		storageMemo.Unlock()
		return nil, false
	}
	cells, at := storageMemo.cells, storageMemo.at
	storageMemo.Unlock()
	return storageFrom(cells, at, hidden(hiddenIDs), s.libraryNames(ctx)), true
}

// StorageWait works storage out and waits for it (for tests).
func (s *Store) StorageWait(ctx context.Context, hiddenIDs []string) (*Storage, error) {
	cells, err := s.storageCells(ctx)
	if err != nil {
		return nil, err
	}
	return storageFrom(cells, time.Now(), hidden(hiddenIDs), s.libraryNames(ctx)), nil
}

func storageFrom(cells map[storageCell]*StorageRow, at time.Time, hide map[string]bool, names map[string]string) *Storage {
	out := &Storage{At: at.Unix()}
	libs, quals := map[string]*StorageRow{}, map[string]*StorageRow{}
	for c, v := range cells {
		if hide[c.section] {
			continue
		}
		out.Bytes += v.Bytes
		out.Files += v.Files
		name := names[c.section]
		if name == "" {
			name = "Library " + c.section
		}
		if libs[c.section] == nil {
			libs[c.section] = &StorageRow{Name: name, Section: c.section}
		}
		libs[c.section].Bytes += v.Bytes
		libs[c.section].Files += v.Files
		if quals[c.quality] == nil {
			quals[c.quality] = &StorageRow{Name: c.quality}
		}
		quals[c.quality].Bytes += v.Bytes
		quals[c.quality].Files += v.Files
	}
	list := func(m map[string]*StorageRow) []StorageRow {
		l := make([]StorageRow, 0, len(m))
		for _, v := range m {
			l = append(l, *v)
		}
		sort.Slice(l, func(i, j int) bool {
			if l[i].Bytes != l[j].Bytes {
				return l[i].Bytes > l[j].Bytes
			}
			return l[i].Name < l[j].Name
		})
		return l
	}
	out.Libraries, out.Qualities = list(libs), list(quals)
	return out
}

// Quality names a video's resolution in plain words.
func Quality(res string, kind string) string {
	if kind == "track" {
		return "Music"
	}
	switch strings.ToLower(strings.TrimSpace(res)) {
	case "4k", "2160", "2160p":
		return "4K"
	case "1080", "1080p":
		return "1080p (Full HD)"
	case "720", "720p":
		return "720p (HD)"
	case "":
		return "Not known"
	default:
		return "Below 720p (SD)"
	}
}

func (s *Store) storageCells(ctx context.Context) (map[storageCell]*StorageRow, error) {
	rs, err := s.DB.QueryContext(ctx, `SELECT type, COALESCE(section_id,''), data FROM plex_items
		WHERE deleted_at IS NULL AND type IN ('movie','episode','track') AND data IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	cells := map[storageCell]*StorageRow{}
	for rs.Next() {
		var typ, sid string
		var data []byte
		if err := rs.Scan(&typ, &sid, &data); err != nil {
			return nil, err
		}
		raw, err := unpack(data)
		if err != nil {
			raw = data // stored unpacked
		}
		var md struct {
			Media []struct {
				VideoResolution string `json:"videoResolution"`
				Part            []struct {
					Size int64 `json:"size"`
				} `json:"Part"`
			} `json:"Media"`
		}
		if json.Unmarshal(raw, &md) != nil {
			continue
		}
		for _, m := range md.Media {
			c := storageCell{sid, Quality(m.VideoResolution, typ)}
			v := cells[c]
			if v == nil {
				v = &StorageRow{}
				cells[c] = v
			}
			for _, p := range m.Part {
				v.Bytes += p.Size
				v.Files++
			}
		}
	}
	return cells, rs.Err()
}
