package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// gen, which tells caches their answers are stale, moves only when plays or
// media really change, and inside a transaction only once it commits.
func TestGenMovesOnRealChangesAfterCommit(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	g0 := st.gen.Load()
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	if st.gen.Load() == g0 {
		t.Fatal("a new title is a change")
	}
	g1 := st.gen.Load()
	again := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	if err := st.UpsertMedia(ctx, &again); err != nil || again.ID != m.ID {
		t.Fatal(err)
	}
	if st.gen.Load() != g1 {
		t.Fatal("the same title again changes nothing")
	}
	more := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277", TMDB: 949}}
	if err := st.UpsertMedia(ctx, &more); err != nil {
		t.Fatal(err)
	}
	if st.gen.Load() == g1 {
		t.Fatal("a newly known id is a change")
	}
	// Inside a transaction: not before the commit.
	g2 := st.gen.Load()
	err := st.InTx(ctx, func(ctx context.Context) error {
		if _, err := st.RecordPlay(ctx, m.ID, "sam", time.Now(), "test", "", false); err != nil {
			return err
		}
		if _, err := st.RecordPlay(ctx, m.ID, "alex", time.Now(), "test", "", false); err != nil {
			return err
		}
		if st.gen.Load() != g2 {
			t.Error("gen moved before the commit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if st.gen.Load() != g2+1 {
		t.Fatalf("one commit, one move: %d -> %d", g2, st.gen.Load())
	}
	// Rolled back: nothing changed.
	g3 := st.gen.Load()
	_ = st.InTx(ctx, func(ctx context.Context) error {
		if _, err := st.RecordPlay(ctx, m.ID, "kim", time.Now(), "test", "", false); err != nil {
			return err
		}
		return errors.New("stop")
	})
	if st.gen.Load() != g3 {
		t.Fatal("a rolled-back transaction changed nothing")
	}
	// A play already recorded changes nothing either.
	if _, err := st.RecordPlay(ctx, m.ID, "sam", time.Now(), "test", "", false); err != nil {
		t.Fatal(err)
	}
	if st.gen.Load() != g3 {
		t.Fatal("a duplicate play changed nothing")
	}
}

// The cursor for a deep page is the same whichever end it is counted from.
func TestHistoryCursorFromEitherEnd(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	base := time.Now().Add(-1000 * time.Hour)
	for i := 0; i < 57; i++ {
		m := model.Media{Kind: model.Movie, Title: fmt.Sprintf("Film %03d", i), Year: 2000}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		// Pairs share a time, so the id breaks ties.
		if _, err := st.RecordPlay(ctx, m.ID, "sam", base.Add(time.Duration(i/2)*time.Hour), "test", "", false); err != nil {
			t.Fatal(err)
		}
	}
	q := HistoryQuery{User: "sam", Limit: 10}
	all, err := st.History(ctx, HistoryQuery{User: "sam", Limit: 500})
	if err != nil || len(all) != 57 {
		t.Fatalf("history: %d %v", len(all), err)
	}
	for skip := 1; skip <= 57; skip++ {
		ts, id, err := st.HistoryCursorAt(ctx, q, skip)
		if err != nil {
			t.Fatal(err)
		}
		if want := all[skip-1]; ts != want.WatchedAt || id != want.ID {
			t.Fatalf("skip %d: got %d/%d, want %d/%d", skip, ts, id, want.WatchedAt, want.ID)
		}
	}
}

// Sonarr and Radarr titles are found by each id, and an id match beats a
// title of the same name in the same instance.
func TestArrFindByEachID(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	items := []ArrItem{
		{Instance: "radarr", ArrID: 1, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 949, IMDB: "tt0113277"},
		{Instance: "radarr", ArrID: 2, Kind: "movie", Title: "Heat", Year: 1986},
		{Instance: "radarr4k", ArrID: 7, Kind: "movie", Title: "Thief", Year: 1981, IMDB: "tt0083190"},
		{Instance: "sonarr", ArrID: 3, Kind: "series", Title: "Crime Story", TVDB: 77000},
	}
	for _, it := range items {
		it.Data = []byte(`{}`)
		if _, err := st.SaveArrItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	find := func(kind, title string, year, tvdb, tmdb int, imdb string) string {
		t.Helper()
		recs, err := st.ArrFind(ctx, kind, title, year, tvdb, tmdb, imdb)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range recs {
			out = append(out, fmt.Sprintf("%s/%d", r.Instance, r.ArrID))
		}
		return strings.Join(out, " ")
	}
	if got := find("movie", "", 0, 0, 0, "tt0083190"); got != "radarr4k/7" {
		t.Fatalf("by imdb: %q", got)
	}
	if got := find("movie", "", 0, 0, 949, ""); got != "radarr/1" {
		t.Fatalf("by tmdb: %q", got)
	}
	if got := find("series", "", 0, 77000, 0, ""); got != "sonarr/3" {
		t.Fatalf("by tvdb: %q", got)
	}
	if got := find("movie", "heat", 1986, 0, 0, ""); got != "radarr/2" {
		t.Fatalf("by name and year: %q", got)
	}
	// The name matches both, but the id says which.
	if got := find("movie", "Heat", 0, 0, 0, "tt0113277"); got != "radarr/1" {
		t.Fatalf("id before name: %q", got)
	}
	if got := find("series", "", 0, 0, 0, "tt0113277"); got != "" {
		t.Fatalf("kinds don't mix: %q", got)
	}
	if got := find("movie", "", 0, 0, 0, ""); got != "" {
		t.Fatalf("nothing to look by: %q", got)
	}
}

// The indexes the speed fixes need exist, and one person's plays are read
// through an index rather than by reading every play.
func TestSpeedIndexes(t *testing.T) {
	st := openTest(t)
	for _, name := range []string{"plays_user_media", "arr_items_imdb", "recs_kind_title"} {
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&n); err != nil || n != 1 {
			t.Fatalf("index %s: %d %v", name, n, err)
		}
	}
	q := forUser(`SELECT DISTINCT m.kind FROM plays p JOIN media m ON m.id=p.media_id WHERE (?1='' OR p.user=?1) AND m.kind!='track'`, "sam")
	rows, err := st.DB.Query(`EXPLAIN QUERY PLAN `+q, "sam")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if p := strings.Join(plan, "; "); !strings.Contains(p, "USING") || !strings.Contains(p, "user=?") {
		t.Fatalf("one person's plays should come from an index: %s", p)
	}
	if got := forUser(`WHERE (?1='' OR p.user=?1) AND (?1='' OR r.user=?1)`, ""); got != `WHERE ?1='' AND ?1=''` {
		t.Fatalf("everyone: %q", got)
	}
	if got := forUser(`WHERE (?1='' OR p.user=?1) AND (?1='' OR r.user=?1)`, "sam"); got != `WHERE p.user=?1 AND r.user=?1` {
		t.Fatalf("one person: %q", got)
	}
}

// Stats for one person and for everyone still count the right plays.
func TestStatsPerPersonAfterForUser(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	for i, user := range []string{"sam", "sam", "alex"} {
		m := model.Media{Kind: model.Movie, Title: fmt.Sprintf("Film %d", i), Year: 2000, DurationS: 3600}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordPlay(ctx, m.ID, user, time.Now(), "test", "", false); err != nil {
			t.Fatal(err)
		}
	}
	for user, want := range map[string]int64{"": 3, "sam": 2, "alex": 1, "nobody": 0} {
		s, err := st.Stats(ctx, user)
		if err != nil || s.Movies != want || s.ThisYear != want {
			t.Fatalf("%q: %+v %v", user, s, err)
		}
		seen, err := st.SeenSet(ctx, user)
		if err != nil || int64(len(seen)) != 2*want {
			t.Fatalf("%q seen: %d %v", user, len(seen), err)
		}
	}
}
