package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Totals for someone with Plex libraries hidden from them leave out the
// plays of titles held only in those libraries. The full totals stay shared
// and cached as before; what is hidden is worked out on its own (it touches
// only the hidden titles' plays, so it is quick) and taken off.

// hiddenKeep is how long a hidden part is kept while plays don't change.
// Library membership can change without plays changing, so it doesn't
// live forever.
const hiddenKeep = 5 * time.Minute

type hiddenHit struct {
	gen int64
	at  time.Time
	val any
}

type hiddenCache struct {
	mu sync.Mutex
	m  map[string]hiddenHit
}

func (c *hiddenCache) get(s *Store, key string, load func() (any, error)) (any, error) {
	gen := s.gen.Load()
	c.mu.Lock()
	hit, ok := c.m[key]
	c.mu.Unlock()
	if ok && hit.gen == gen && time.Since(hit.at) < hiddenKeep {
		return hit.val, nil
	}
	v, err := load()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.m == nil || len(c.m) > 256 {
		c.m = map[string]hiddenHit{}
	}
	c.m[key] = hiddenHit{gen: gen, at: time.Now(), val: v}
	c.mu.Unlock()
	return v, nil
}

// ForgetHidden drops every worked-out hidden part, for when who may see
// which library has changed.
func (s *Store) ForgetHidden() {
	s.hiddenC.mu.Lock()
	s.hiddenC.m = nil
	s.hiddenC.mu.Unlock()
}

// HiddenMedia is the media ids, as a JSON list, of titles held only in
// the given Plex libraries: the same rule as the history's (a title the
// archive doesn't place stays shown). "[]" when nothing is hidden, so it
// can always be passed to `p.media_id NOT IN (SELECT value FROM json_each(?))`.
func (s *Store) HiddenMedia(ctx context.Context, hidden []string) (string, error) {
	if len(hidden) == 0 {
		return "[]", nil
	}
	h := hiddenJSON(hidden)
	v, err := s.hiddenC.get(s, "media|"+h, func() (any, error) {
		rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT m.id FROM plex_items pi JOIN media m ON m.plex_guid = pi.guid
			WHERE pi.section_id IN (SELECT value FROM json_each(?1))
			AND NOT EXISTS (SELECT 1 FROM plex_items o WHERE o.guid = m.plex_guid AND o.section_id NOT IN (SELECT value FROM json_each(?1)))
			ORDER BY m.id`, h)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		ids := []int64{}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		b, _ := json.Marshal(ids)
		return string(b), nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

// NotHidden is the condition that keeps a play (as p) of a title not
// hidden; its one argument is HiddenMedia's list.
const NotHidden = `p.media_id NOT IN (SELECT value FROM json_each(?))`

// hiddenStats is the part of one person's totals (everyone's with user
// "") that comes from titles only in the hidden libraries.
func (s *Store) hiddenStats(ctx context.Context, user string, hidden []string) (*Stats, error) {
	ids, err := s.HiddenMedia(ctx, hidden)
	if err != nil {
		return nil, err
	}
	v, err := s.hiddenC.get(s, fmt.Sprint("stats|", user, "|", hiddenJSON(hidden), "|", time.Now().Year()), func() (any, error) {
		st := &Stats{}
		if ids == "[]" {
			return st, nil
		}
		in := `p.media_id IN (SELECT value FROM json_each(?2))`
		if err := s.DB.QueryRowContext(ctx, forUser(`SELECT
			COALESCE(SUM(m.kind='movie'),0), COALESCE(SUM(m.kind='episode'),0), COALESCE(SUM(m.kind='track'),0),
			COALESCE(SUM(CASE WHEN m.kind!='track' THEN m.duration_s END),0),
			COALESCE(SUM(CASE WHEN m.kind='track' THEN m.duration_s END),0)
			FROM plays p JOIN media m ON m.id=p.media_id WHERE `+in+` AND (?1='' OR p.user=?1)`, user), user, ids).
			Scan(&st.Movies, &st.Episodes, &st.Tracks, &st.Seconds, &st.ListenSeconds); err != nil {
			return nil, err
		}
		st.Plays = st.Movies + st.Episodes
		yearStart := time.Date(time.Now().Year(), 1, 1, 0, 0, 0, 0, time.Local).Unix()
		if err := s.DB.QueryRowContext(ctx, forUser(`SELECT COUNT(*) FROM plays p JOIN media m ON m.id=p.media_id
			WHERE `+in+` AND p.watched_at >= ?3 AND m.kind!='track' AND (?1='' OR p.user=?1)`, user), user, ids, yearStart).Scan(&st.ThisYear); err != nil {
			return nil, err
		}
		rows, err := s.DB.QueryContext(ctx, forUser(`SELECT CAST(strftime('%Y', p.watched_at, 'unixepoch') AS INTEGER) y,
			COALESCE(SUM(m.kind='movie'),0), COALESCE(SUM(m.kind='episode'),0), COALESCE(SUM(m.kind='track'),0),
			COALESCE(SUM(CASE WHEN m.kind!='track' THEN m.duration_s END),0)
			FROM plays p JOIN media m ON m.id=p.media_id WHERE `+in+` AND (?1='' OR p.user=?1) GROUP BY y`, user), user, ids)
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
			st.Years = append(st.Years, y)
		}
		rows.Close()
		// Shows and artists counted only through hidden titles.
		key := `COALESCE(m.show_tvdb, m.show_tmdb, m.show_title)`
		if err := s.DB.QueryRowContext(ctx, forUser(`SELECT COUNT(*) FROM (SELECT DISTINCT `+key+` k FROM plays p JOIN media m ON m.id=p.media_id
			WHERE `+in+` AND m.kind='episode' AND (?1='' OR p.user=?1)) h
			WHERE NOT EXISTS (SELECT 1 FROM media m JOIN plays p ON p.media_id=m.id
				WHERE m.kind='episode' AND `+key+` = h.k AND p.media_id NOT IN (SELECT value FROM json_each(?2)) AND (?1='' OR p.user=?1))`, user), user, ids).
			Scan(&st.Shows); err != nil {
			return nil, err
		}
		if err := s.DB.QueryRowContext(ctx, forUser(`SELECT COUNT(*) FROM (SELECT DISTINCT m.show_title k FROM plays p JOIN media m ON m.id=p.media_id
			WHERE `+in+` AND m.kind='track' AND m.show_title IS NOT NULL AND (?1='' OR p.user=?1)) h
			WHERE NOT EXISTS (SELECT 1 FROM media m JOIN plays p ON p.media_id=m.id
				WHERE m.kind='track' AND m.show_title = h.k AND p.media_id NOT IN (SELECT value FROM json_each(?2)) AND (?1='' OR p.user=?1))`, user), user, ids).
			Scan(&st.Artists); err != nil {
			return nil, err
		}
		return st, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*Stats), nil
}

// StatsSeenBy is StatsNow without the plays of titles only in the hidden
// Plex libraries. With none hidden it is StatsNow itself. The result is a
// copy when anything was taken off; the top lists are left to the caller.
func (s *Store) StatsSeenBy(ctx context.Context, user string, hidden []string) (*Stats, bool) {
	st, updating := s.StatsNow(ctx, user)
	if len(hidden) == 0 || st == nil {
		return st, updating
	}
	h, err := s.hiddenStats(ctx, user, hidden)
	if err != nil {
		// Better to show nothing than numbers that count hidden plays.
		return &Stats{}, true
	}
	return subtractStats(st, h), updating
}

func subtractStats(all, h *Stats) *Stats {
	c := *all
	sub := func(a, b int64) int64 { return max(0, a-b) }
	c.Plays, c.Movies, c.Episodes = sub(all.Plays, h.Plays), sub(all.Movies, h.Movies), sub(all.Episodes, h.Episodes)
	c.Shows, c.Seconds, c.Tracks = sub(all.Shows, h.Shows), sub(all.Seconds, h.Seconds), sub(all.Tracks, h.Tracks)
	c.Artists, c.ListenSeconds, c.ThisYear = sub(all.Artists, h.Artists), sub(all.ListenSeconds, h.ListenSeconds), sub(all.ThisYear, h.ThisYear)
	off := map[int]YearCount{}
	for _, y := range h.Years {
		off[y.Year] = y
	}
	c.Years, c.MaxYear = nil, 0
	for _, y := range all.Years {
		if o, ok := off[y.Year]; ok {
			y.Movies, y.Episodes, y.Tracks, y.Seconds = sub(y.Movies, o.Movies), sub(y.Episodes, o.Episodes), sub(y.Tracks, o.Tracks), sub(y.Seconds, o.Seconds)
			y.Plays = y.Movies + y.Episodes
			if y.Plays == 0 && y.Tracks == 0 {
				continue
			}
		}
		c.MaxYear = max(c.MaxYear, y.Plays)
		c.Years = append(c.Years, y)
	}
	return &c
}

// UsersSeenBy is Users with each person's count less their plays of
// titles only in the hidden libraries. People left with none stay listed:
// the person is not hidden, only some of what they watched.
func (s *Store) UsersSeenBy(ctx context.Context, users []NameCount, hidden []string) []NameCount {
	if len(hidden) == 0 || len(users) == 0 {
		return users
	}
	ids, err := s.HiddenMedia(ctx, hidden)
	if err != nil || ids == "[]" {
		return users
	}
	v, err := s.hiddenC.get(s, "users|"+ids, func() (any, error) {
		rows, err := s.DB.QueryContext(ctx, `SELECT user, COUNT(*) FROM plays WHERE media_id IN (SELECT value FROM json_each(?)) GROUP BY user`, ids)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		off := map[string]int64{}
		for rows.Next() {
			var u string
			var n int64
			if err := rows.Scan(&u, &n); err != nil {
				return nil, err
			}
			off[strings.ToLower(u)] = n
		}
		return off, rows.Err()
	})
	if err != nil {
		return users
	}
	off := v.(map[string]int64)
	out := make([]NameCount, len(users))
	for i, u := range users {
		u.Count = max(0, u.Count-off[strings.ToLower(u.Name)])
		out[i] = u
	}
	return out
}
