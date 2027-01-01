package store

import (
	"context"
	"sort"
	"strings"
	"time"
)

// ---------- ignored recommendations ----------

// IgnoredRec is a title someone asked never to be recommended again.
type IgnoredRec struct {
	Kind  string
	Title string
	Norm  string
	Year  int
	At    int64
	// Watched: set aside because it was already watched elsewhere, not because
	// it was unwanted.
	Watched bool
}

// RecKey identifies a recommended title regardless of spelling or year.
func RecKey(kind, title string) string { return kind + "|" + NormTitle(title) }

func (s *Store) IgnoreRec(ctx context.Context, user, kind, title string, year int) error {
	return s.setRecAside(ctx, user, kind, title, year, "ignore")
}

// MarkRecWatched sets a recommendation aside as already watched.
func (s *Store) MarkRecWatched(ctx context.Context, user, kind, title string, year int) error {
	return s.setRecAside(ctx, user, kind, title, year, "watched")
}

func (s *Store) setRecAside(ctx context.Context, user, kind, title string, year int, reason string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO rec_ignores(user,kind,norm,title,year,created_at,reason) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(user,kind,norm) DO UPDATE SET title=excluded.title, year=excluded.year, created_at=excluded.created_at, reason=excluded.reason`,
		user, kind, NormTitle(title), strings.TrimSpace(title), ni(year), time.Now().Unix(), reason)
	return err
}

func (s *Store) UnignoreRec(ctx context.Context, user, kind, norm string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM rec_ignores WHERE user=? AND kind=? AND norm=?`, user, kind, norm)
	return err
}

func (s *Store) IgnoredRecs(ctx context.Context, user string) ([]IgnoredRec, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, title, norm, COALESCE(year,0), created_at, COALESCE(reason,'')='watched' FROM rec_ignores
		WHERE user=? ORDER BY created_at DESC`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IgnoredRec
	for rows.Next() {
		var r IgnoredRec
		if err := rows.Scan(&r.Kind, &r.Title, &r.Norm, &r.Year, &r.At, &r.Watched); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// IgnoredLatest returns the newest titles a person ignored, and how many there
// are, leaving out the ones set aside because they were watched.
func (s *Store) IgnoredLatest(ctx context.Context, user string, limit int) ([]IgnoredRec, int, error) {
	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM rec_ignores WHERE user=? AND COALESCE(reason,'')<>'watched'`, user).Scan(&total); err != nil || total == 0 {
		return nil, 0, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, title, norm, COALESCE(year,0), created_at FROM rec_ignores
		WHERE user=? AND COALESCE(reason,'')<>'watched' ORDER BY created_at DESC LIMIT ?`, user, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []IgnoredRec
	for rows.Next() {
		var r IgnoredRec
		if err := rows.Scan(&r.Kind, &r.Title, &r.Norm, &r.Year, &r.At); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// IgnoredSet returns RecKey values a person has ignored.
func (s *Store) IgnoredSet(ctx context.Context, user string) (map[string]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, norm FROM rec_ignores WHERE user=?`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var kind, norm string
		if err := rows.Scan(&kind, &norm); err != nil {
			return nil, err
		}
		out[kind+"|"+norm] = true
	}
	return out, rows.Err()
}

// ---------- refreshing ----------

// RecUsers lists everyone who has asked for recommendations at least once.
func (s *Store) RecUsers(ctx context.Context) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT user FROM rec_runs ORDER BY user`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// LastRecRunAt is when a person's newest run was made (0 if never).
func (s *Store) LastRecRunAt(ctx context.Context, user string) (int64, error) {
	var at int64
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(created_at),0) FROM rec_runs WHERE user=?`, user).Scan(&at)
	return at, err
}

// ---------- sources ----------

// PlaySourceFamilies counts plays by where they came from, grouped by the
// part before the first dash ("plex-webhook" and "plex-live" are both "plex").
//
// It reads every play, so the answer is kept until plays change: the
// Recommendations page asks on every load.
func (s *Store) PlaySourceFamilies(ctx context.Context) ([]NameCount, error) {
	// Folded from the plays-per-source totals, which come from an index and
	// are shared with the Streaming page, instead of a second pass over plays.
	sources, err := s.SourceCounts(ctx)
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	var out []NameCount
	for _, src := range sources {
		if src.Name == "" {
			continue
		}
		fam, _, _ := strings.Cut(src.Name, "-")
		i, ok := at[fam]
		if !ok {
			i = len(out)
			at[fam] = i
			out = append(out, NameCount{Name: fam})
		}
		out[i].Count += src.Count
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Count > out[b].Count })
	return out, nil
}

// familyFilter is the SQL test for "this play's source family is in fams".
// fams is ",plex,trakt," style; "" means every family.
const familyFilter = `(?F='' OR instr(?F, ','||substr(p.source,1,instr(p.source||'-','-')-1)||',')>0)`

func withFamilies(q, fams string) (string, string) {
	return strings.ReplaceAll(q, "?F", "?9"), fams
}

// MostPlayedFrom is MostPlayed limited to plays from the given source families.
func (s *Store) MostPlayedFrom(ctx context.Context, user string, includePrivate bool, fams string, limit int) ([]Rated, error) {
	q, f := withFamilies(`SELECT CASE WHEN m.kind='episode' THEN 'show' ELSE m.kind END, `+titleExpr+`,
		COALESCE(CASE WHEN m.kind='movie' THEN m.year END,0), 0, COUNT(*) c
		FROM plays p JOIN media m ON m.id=p.media_id
		WHERE (?1='' OR p.user=?1) AND (?2 OR p.private=0) AND m.kind!='track' AND `+familyFilter+`
		GROUP BY 1, 2 ORDER BY c DESC LIMIT ?3`, fams)
	return s.rated(ctx, forUser(q, user), user, includePrivate, limit, nil, nil, nil, nil, nil, f)
}

// RecentTitlesFrom is RecentTitles limited to plays from the given source families.
func (s *Store) RecentTitlesFrom(ctx context.Context, user string, includePrivate bool, fams string, limit int) ([]Rated, error) {
	q, f := withFamilies(`SELECT CASE WHEN m.kind='episode' THEN 'show' ELSE m.kind END, `+titleExpr+`,
		COALESCE(CASE WHEN m.kind='movie' THEN m.year END,0), 0, COUNT(*)
		FROM plays p JOIN media m ON m.id=p.media_id
		WHERE (?1='' OR p.user=?1) AND (?2 OR p.private=0) AND m.kind!='track' AND p.watched_at > ?4 AND `+familyFilter+`
		GROUP BY 1, 2 ORDER BY MAX(p.watched_at) DESC LIMIT ?3`, fams)
	return s.rated(ctx, forUser(q, user), user, includePrivate, limit, time.Now().AddDate(0, -6, 0).Unix(), nil, nil, nil, nil, f)
}

// ArrLibrary returns titles in one Sonarr, Radarr or Whisparr instance,
// newest releases first.
func (s *Store) ArrLibrary(ctx context.Context, instance string, limit int) ([]Rated, error) {
	return s.rated(ctx, `SELECT CASE WHEN kind='series' THEN 'show' ELSE 'movie' END, COALESCE(title,''), COALESCE(year,0), 0, 0
		FROM arr_items WHERE instance=? AND deleted_at IS NULL AND COALESCE(title,'')<>''
		ORDER BY COALESCE(year,0) DESC, title LIMIT ?`, instance, limit)
}

// ArrHaveSet returns RecKey values for everything in the given instances.
func (s *Store) ArrHaveSet(ctx context.Context, instances []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, in := range instances {
		rows, err := s.ArrLibrary(ctx, in, 1_000_000)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[RecKey(r.Kind, r.Title)] = true
		}
	}
	return out, nil
}

// RecRunUser is whose taste a run was made for.
func (s *Store) RecRunUser(ctx context.Context, runID int64) (string, error) {
	var u string
	err := s.DB.QueryRowContext(ctx, `SELECT user FROM rec_runs WHERE id=?`, runID).Scan(&u)
	return u, err
}

// VisibleRecCount counts the titles on a person's list that aren't set aside.
func (s *Store) VisibleRecCount(ctx context.Context, user string) (int, error) {
	ignored, err := s.IgnoredSet(ctx, user)
	if err != nil {
		return 0, err
	}
	list, err := s.RecList(ctx, user)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range list {
		if !ignored[RecKey(c.Kind, c.Title)] {
			n++
		}
	}
	return n, nil
}

// SeenSetNow is SeenSet for pages, which ask on every load. The answer is
// kept until plays change. When they have, a quick history is read again on
// the spot. A long one is not: the page gets the answer it already had, and
// the new one is worked out behind it for the next load, so a play arriving
// never makes the Recommendations page wait half a minute.
func (s *Store) SeenSetNow(ctx context.Context, user string) (map[string]bool, error) {
	gen := s.gen.Load()
	s.famMu.Lock()
	c, ok := s.seenSets[user]
	if ok && (c.gen == gen || c.took > seenSetSlow) {
		if c.gen != gen && !s.seenBusy[user] && time.Since(c.at) >= rebuildGap {
			if s.seenBusy == nil {
				s.seenBusy = map[string]bool{}
			}
			s.seenBusy[user] = true
			go func() {
				_, _ = s.loadSeenSet(context.Background(), user)
				s.famMu.Lock()
				delete(s.seenBusy, user)
				s.famMu.Unlock()
			}()
		}
		s.famMu.Unlock()
		return c.set, nil
	}
	s.famMu.Unlock()
	return s.loadSeenSet(ctx, user)
}

// seenSetSlow is how long building a watched set may take before pages stop
// waiting for a fresh one.
const seenSetSlow = 300 * time.Millisecond

func (s *Store) loadSeenSet(ctx context.Context, user string) (map[string]bool, error) {
	gen := s.gen.Load()
	start := time.Now()
	set, err := s.SeenSet(ctx, user)
	if err != nil {
		return nil, err
	}
	s.famMu.Lock()
	if s.seenSets == nil {
		s.seenSets = map[string]cachedSeen{}
	}
	s.seenSets[user] = cachedSeen{gen: gen, set: set, took: time.Since(start), at: time.Now()}
	s.famMu.Unlock()
	return set, nil
}

type cachedSeen struct {
	gen  int64
	set  map[string]bool
	took time.Duration // how long it took to build
	at   time.Time     // when it was built
}

// RecentRecRuns returns a person's latest runs, without their titles.
func (s *Store) RecentRecRuns(ctx context.Context, user string, limit int) ([]*RecRun, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.id, r.created_at, r.user, r.provider, r.model, COALESCE(r.error,''), COALESCE(r.error_detail,''),
		(SELECT COUNT(*) FROM recs c WHERE c.run_id=r.id) FROM rec_runs r WHERE r.user=? ORDER BY r.id DESC LIMIT ?`, user, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*RecRun
	for rows.Next() {
		r := &RecRun{}
		if err := rows.Scan(&r.ID, &r.CreatedAt, &r.User, &r.Provider, &r.Model, &r.Error, &r.ErrorDetail, &r.Count); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetRecRunError notes why a run stopped early; its titles are kept.
func (s *Store) SetRecRunError(ctx context.Context, id int64, msg, detail string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE rec_runs SET error=?, error_detail=? WHERE id=?`, ns(msg), ns(detail), id)
	return err
}

// WatchedAside is a recommended title someone marked as already watched,
// with the ids its recommendation carried.
type WatchedAside struct {
	User, Kind, Title, IMDB string
	Year, TMDB              int
	MarkedAt                int64 // when "Already watched" was pressed
}

// WatchedAsideRecs lists every title marked "already watched" from
// recommendations.
func (s *Store) WatchedAsideRecs(ctx context.Context) ([]WatchedAside, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.user, i.kind, i.title, COALESCE(i.year,0), i.created_at,
		COALESCE((SELECT c.tmdb FROM recs c JOIN rec_runs r ON r.id=c.run_id WHERE r.user=i.user AND c.kind=i.kind AND c.title=i.title ORDER BY c.id DESC LIMIT 1),0),
		COALESCE((SELECT c.imdb FROM recs c JOIN rec_runs r ON r.id=c.run_id WHERE r.user=i.user AND c.kind=i.kind AND c.title=i.title ORDER BY c.id DESC LIMIT 1),'')
		FROM rec_ignores i WHERE i.reason='watched' ORDER BY i.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WatchedAside
	for rows.Next() {
		var w WatchedAside
		if err := rows.Scan(&w.User, &w.Kind, &w.Title, &w.Year, &w.MarkedAt, &w.TMDB, &w.IMDB); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
