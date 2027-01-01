package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// PurgeSection is one kind of data the Dangerous page can erase. PerUser
// sections are kept for each person; the rest belong to the whole household
// and are only erased when everyone is chosen.
type PurgeSection struct {
	Key, Name, What string
	PerUser         bool
}

// PurgeSections lists what can be purged, in the order the page shows it.
var PurgeSections = []PurgeSection{
	{"history", "Watch history", "Every recorded play of movies, episodes and music.", true},
	{"ratings", "Ratings", "Star ratings for movies, shows and episodes.", true},
	{"recs", "Recommendations", "Recommendation runs, their titles, and everything set aside or marked already watched.", true},
	{"checkins", "Check-ins", "\"Watching now\" check-ins.", true},
	{"dropped", "Dropped shows", "Shows marked as dropped.", true},
	{"shelf", "Books and games activity", "Reading and play activity. With everyone, the books and games themselves too.", true},
	{"watchlist", "Watchlist and lists", "Every title on the watchlist and every list.", false},
	{"comics", "Comics", "Every comic and when it was read.", false},
	{"imports", "Kept import records", "Records imports kept that had no other place (comments, list records and so on).", false},
	{"plexarchive", "Plex archive", "BackTrackarr's copy of Plex items, playlists and their versions. Plex itself isn't touched.", false},
	{"arrarchive", "Sonarr and Radarr archive", "BackTrackarr's copy of Sonarr and Radarr items and settings. Sonarr and Radarr aren't touched.", false},
	{"autodeletelog", "Auto-delete log", "The record of what auto-delete removed.", false},
}

// purgeStep is one table's rows to remove: where is its condition for some
// people (with ?1 standing for the people), everyone its condition for all.
type purgeStep struct {
	table    string
	byUser   string // "" when the table isn't kept per person
	everyone string
}

var purgeSteps = map[string][]purgeStep{
	"history": {{"plays", "user IN (SELECT value FROM json_each(?1))", "?1 IS NOT NULL"},
		{"plex_streams", "user IN (SELECT value FROM json_each(?1))", "?1 IS NOT NULL"}}, // how those plays were sent
	"ratings":  {{"ratings", "user IN (SELECT value FROM json_each(?1))", "?1 IS NOT NULL"}},
	"checkins": {{"checkins", "user IN (SELECT value FROM json_each(?1))", "?1 IS NOT NULL"}},
	"dropped":  {{"dropped_shows", "user IN (SELECT value FROM json_each(?1))", "?1 IS NOT NULL"}},
	"recs": {
		{"recs", "run_id IN (SELECT id FROM rec_runs WHERE user IN (SELECT value FROM json_each(?1)))", "?1 IS NOT NULL"},
		{"rec_runs", "user IN (SELECT value FROM json_each(?1))", "?1 IS NOT NULL"},
		{"rec_ignores", "user IN (SELECT value FROM json_each(?1))", "?1 IS NOT NULL"},
	},
	"shelf": {
		{"shelf_events", "user IN (SELECT value FROM json_each(?1))", "?1 IS NOT NULL"},
		{"shelf_items", "", "?1 IS NOT NULL"},
	},
	"watchlist":     {{"watch_items", "", "?1 IS NOT NULL"}, {"watch_lists", "", "?1 IS NOT NULL"}},
	"comics":        {{"comic_reads", "", "?1 IS NOT NULL"}, {"comics", "", "?1 IS NOT NULL"}},
	"imports":       {{"import_extras", "", "?1 IS NOT NULL"}},
	"plexarchive":   {{"plex_list_items", "", "?1 IS NOT NULL"}, {"plex_lists", "", "?1 IS NOT NULL"}, {"plex_items", "", "?1 IS NOT NULL"}, {"plex_versions", "", "?1 IS NOT NULL"}},
	"arrarchive":    {{"arr_items", "", "?1 IS NOT NULL"}, {"arr_config", "", "?1 IS NOT NULL"}},
	"autodeletelog": {{"autodelete_log", "", "?1 IS NOT NULL"}},
}

// PurgeCount is how many rows a purge would remove from one section, and
// whether it applies to the people chosen.
type PurgeCount struct {
	PurgeSection
	Rows    int
	Skipped bool // a household section, and not everyone was chosen
}

// PurgePeople are everyone with something kept per person, most rows first.
func (s *Store) PurgePeople(ctx context.Context) ([]NameCount, error) {
	return s.nameCounts(ctx, `SELECT user, SUM(n) c FROM (
		SELECT user, COUNT(*) n FROM plays GROUP BY user
		UNION ALL SELECT user, COUNT(*) FROM ratings GROUP BY user
		UNION ALL SELECT user, COUNT(*) FROM rec_runs GROUP BY user
		UNION ALL SELECT user, COUNT(*) FROM rec_ignores GROUP BY user
		UNION ALL SELECT user, COUNT(*) FROM checkins GROUP BY user
		UNION ALL SELECT user, COUNT(*) FROM dropped_shows GROUP BY user
		UNION ALL SELECT user, COUNT(*) FROM shelf_events GROUP BY user)
		WHERE user <> '' GROUP BY user ORDER BY c DESC, user`)
}

// purgeWho turns the chosen people into the JSON list the queries read.
// nil (or empty) means everyone.
func (s *Store) purgeWho(ctx context.Context, users []string) string {
	seen := map[string]bool{}
	var out []string
	for _, u := range users {
		for _, n := range []string{u, s.canonical(ctx, u)} {
			if n = strings.TrimSpace(n); n != "" && !seen[n] {
				seen[n] = true
				out = append(out, `"`+strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(n)+`"`)
			}
		}
	}
	return "[" + strings.Join(out, ",") + "]"
}

// PurgeCounts says what Purge would remove, without removing anything.
// users nil means everyone.
func (s *Store) PurgeCounts(ctx context.Context, users []string, sections []string) ([]PurgeCount, error) {
	who := s.purgeWho(ctx, users)
	var out []PurgeCount
	for _, sec := range PurgeSections {
		if !contains(sections, sec.Key) {
			continue
		}
		c := PurgeCount{PurgeSection: sec}
		for _, st := range purgeSteps[sec.Key] {
			where := st.everyone
			if len(users) > 0 {
				if st.byUser == "" {
					if !sec.PerUser {
						c.Skipped = true
					}
					continue
				}
				where = st.byUser
			}
			var n int
			if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+st.table+` WHERE `+where, who).Scan(&n); err != nil {
				return nil, fmt.Errorf("%s: %w", st.table, err)
			}
			c.Rows += n
		}
		out = append(out, c)
	}
	return out, nil
}

// Purge erases the chosen sections for the chosen people (nil: everyone)
// and returns how many rows went from each. Plays go in batches, so pages
// and new plays aren't held up behind one huge delete. Nothing outside
// BackTrackarr's own database is touched.
func (s *Store) Purge(ctx context.Context, users []string, sections []string, report func(string)) (map[string]int, error) {
	defer s.forgetCounts()
	defer s.forgetUsers(ctx)
	who := s.purgeWho(ctx, users)
	done := map[string]int{}
	defer s.changed(ctx)
	for _, sec := range PurgeSections {
		if !contains(sections, sec.Key) {
			continue
		}
		for _, st := range purgeSteps[sec.Key] {
			where := st.everyone
			if len(users) > 0 {
				if st.byUser == "" {
					continue
				}
				where = st.byUser
			}
			n, err := s.purgeTable(ctx, st.table, where, who)
			done[sec.Key] += n
			if err != nil {
				return done, fmt.Errorf("%s: %w", sec.Name, err)
			}
		}
		if report != nil {
			report(fmt.Sprintf("%s: %d removed", sec.Name, done[sec.Key]))
		}
	}
	return done, nil
}

// purgeTable deletes a table's matching rows; plays in batches of 5,000.
func (s *Store) purgeTable(ctx context.Context, table, where, who string) (int, error) {
	if table != "plays" {
		n := 0
		err := s.InTx(ctx, func(ctx context.Context) error {
			res, err := s.q(ctx).ExecContext(ctx, `DELETE FROM `+table+` WHERE `+where, who)
			if err != nil {
				return err
			}
			c, _ := res.RowsAffected()
			n = int(c)
			return nil
		})
		return n, err
	}
	total := 0
	for {
		n := 0
		err := s.InTx(ctx, func(ctx context.Context) error {
			res, err := s.q(ctx).ExecContext(ctx, `DELETE FROM plays WHERE id IN (SELECT id FROM plays WHERE `+where+` LIMIT 5000)`, who)
			if err != nil {
				return err
			}
			c, _ := res.RowsAffected()
			n = int(c)
			return nil
		})
		total += n
		if err != nil || n == 0 {
			return total, err
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// DuplicatePlay is one play that repeats an earlier play of the same title
// by the same person.
type DuplicatePlay struct {
	ID      int64  `json:"id"`
	User    string `json:"user"`
	Title   string `json:"title"`
	At      int64  `json:"at"`
	KeptAt  int64  `json:"kept_at"`
	Source  string `json:"source"`
	KeptSrc string `json:"kept_source"`
}

// DuplicatePlays finds plays of the same title by the same person within
// window of the play kept before them. The first play of each run is kept;
// a run continues while each play is within window of the previous one.
// users nil means everyone.
func (s *Store) DuplicatePlays(ctx context.Context, users []string, window time.Duration) ([]DuplicatePlay, error) {
	who := s.purgeWho(ctx, users)
	rows, err := s.DB.QueryContext(ctx, `SELECT p.id, p.user, p.media_id, p.watched_at, p.source,
		CASE WHEN m.kind='episode' THEN COALESCE(NULLIF(m.show_title,''), m.title) || ' · S' || printf('%02d', COALESCE(m.season,0)) || 'E' || printf('%02d', COALESCE(m.episode,0))
		ELSE m.title END
		FROM plays p JOIN media m ON m.id = p.media_id
		WHERE (?1 = '[]' OR p.user IN (SELECT value FROM json_each(?1)))
		ORDER BY p.user, p.media_id, p.watched_at, p.id`, who)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	gap := int64(window / time.Second)
	var out []DuplicatePlay
	var lastUser, lastSrc string
	var lastMedia, lastAt, keptAt int64 = -1, 0, 0
	for rows.Next() {
		var d DuplicatePlay
		var media int64
		if err := rows.Scan(&d.ID, &d.User, &media, &d.At, &d.Source, &d.Title); err != nil {
			return nil, err
		}
		if d.User == lastUser && media == lastMedia && d.At-lastAt <= gap {
			d.KeptAt, d.KeptSrc = keptAt, lastSrc
			out = append(out, d)
		} else {
			keptAt, lastSrc = d.At, d.Source
		}
		lastUser, lastMedia, lastAt = d.User, media, d.At
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out, nil
}

// RemovePlays deletes plays by id, in batches. Imports and Plex scans are
// told not to add them back.
func (s *Store) RemovePlays(ctx context.Context, ids []int64) (int, error) {
	total := 0
	defer s.changed(ctx)
	for from := 0; from < len(ids); from += 1000 {
		part := ids[from:min(from+1000, len(ids))]
		err := s.InTx(ctx, func(ctx context.Context) error {
			for _, id := range part {
				if _, err := s.q(ctx).ExecContext(ctx, `INSERT OR IGNORE INTO removed_plays(media_id,user,watched_at,removed_at)
					SELECT media_id, user, watched_at, ? FROM plays WHERE id = ?`, time.Now().Unix(), id); err != nil {
					return err
				}
				res, err := s.q(ctx).ExecContext(ctx, `DELETE FROM plays WHERE id = ?`, id)
				if err != nil {
					return err
				}
				n, _ := res.RowsAffected()
				total += int(n)
			}
			return nil
		})
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
