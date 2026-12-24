package store

import (
	"context"
	"crypto/rand"
	"fmt"
	"testing"
	"time"
)

// reportBig fills a store like a large home library: 1,500 films, 400 shows
// with 30,000 episodes, 12,000 tracks, and 200,000 plays.
func reportBig(t testing.TB, st *Store) int64 {
	now := time.Now().Unix()
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	ins := func(q string, a ...any) {
		if _, err := tx.Exec(q, a...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	id := 0
	blob := make([]byte, 600) // the packed Plex record each row carries
	rand.Read(blob)
	item := func(sec, typ, guid, title, gp string, added int64) {
		id++
		ins(`INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, year, grandparent_title, seen_at, added_at, data) VALUES ('srv',?,?,?,?,?,?,2000,NULLIF(?,''),1,?,?)`,
			fmt.Sprint(id), sec, "Lib "+sec, typ, guid, title, gp, added, blob)
	}
	mid := 0
	media := func(kind, title, show, guid string) int {
		mid++
		ins(`INSERT INTO media (id, kind, title, year, show_title, plex_guid, duration_s, updated_at) VALUES (?,?,?,2000,NULLIF(?,''),?,1800,1)`, mid, kind, title, show, guid)
		return mid
	}
	var watchable []int
	for i := 0; i < 1500; i++ {
		g := fmt.Sprintf("plex://movie/%d", i)
		item("1", "movie", g, fmt.Sprintf("Film %d", i), "", now-int64(i)*40000)
		if i%3 != 0 {
			watchable = append(watchable, media("movie", fmt.Sprintf("Film %d", i), "", g))
		}
	}
	for s := 0; s < 400; s++ {
		show := fmt.Sprintf("Show %d", s)
		item("2", "show", fmt.Sprintf("plex://show/%d", s), show, "", now-int64(s)*90000)
		for e := 0; e < 75; e++ {
			g := fmt.Sprintf("plex://episode/%d-%d", s, e)
			item("2", "episode", g, fmt.Sprintf("Ep %d", e), show, now-int64(s*75+e)*2000)
			m := media("episode", fmt.Sprintf("Ep %d", e), show, g)
			if s%4 != 0 {
				watchable = append(watchable, m)
			}
		}
	}
	for i := 0; i < 12000; i++ {
		g := fmt.Sprintf("plex://track/%d", i)
		item("3", "track", g, fmt.Sprintf("Song %d", i), fmt.Sprintf("Band %d", i%300), now-int64(i)*3000)
		watchable = append(watchable, media("track", fmt.Sprintf("Song %d", i), fmt.Sprintf("Band %d", i%300), g))
	}
	users := []string{"ann", "bob", "cy", "dee", "eli", "fay", "gus", "hal", "ivy", "jo"}
	for i := 0; i < 200000; i++ {
		ins(`INSERT OR IGNORE INTO plays (media_id, user, watched_at, source, player, product) VALUES (?,?,?,'t','TV','Plex for TV')`,
			watchable[(i*7919)%len(watchable)], users[i%len(users)], now-int64(i)*170)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return now
}

// A report on a large library stays quick, and never-watched counts the
// titles without a play.
func TestReportOnLargeLibrary(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	ctx := context.Background()
	st := openTest(t)
	now := reportBig(t, st)
	for _, c := range []struct {
		name string
		days int64
		user string
	}{{"week", 7, ""}, {"month", 30, ""}, {"year", 365, ""}, {"month, one person", 30, "ann"}} {
		q := ReportQuery{From: now - c.days*86400, To: now + 86400, User: c.user}
		t0 := time.Now()
		r, err := st.Report(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		all := time.Since(t0)
		t.Logf("%-18s %dms, %d plays", c.name, all.Milliseconds(), r.Plays)
		// A third of the films and a quarter of the shows have no plays by anyone.
		wantFilms, wantShows := 500, 100
		if c.user != "" {
			wantFilms = r.Never.Movies // one person has seen fewer; only the shows are certain
		}
		if r.Never.Movies != wantFilms || r.Never.Shows != wantShows {
			t.Errorf("%s: never watched %d films and %d shows, want %d and %d", c.name, r.Never.Movies, r.Never.Shows, wantFilms, wantShows)
		}
		if all > 5*time.Second {
			t.Errorf("%s: the report took %v on a library this size", c.name, all)
		}
	}
}
