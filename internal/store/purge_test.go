package store

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func purgeFixture(t *testing.T) (*Store, model.Media) {
	t.Helper()
	st := openTest(t)
	ctx := context.Background()
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 0)
	for i, u := range []string{"sam", "sam", "kim", "lee"} {
		st.RecordPlay(ctx, m.ID, u, at.Add(time.Duration(i)*24*time.Hour), "test", "", false)
	}
	for _, u := range []string{"sam", "kim"} {
		if err := st.SetRating(ctx, m.ID, u, 8, at); err != nil {
			t.Fatal(err)
		}
		if err := st.DropShow(ctx, u, "Andor"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.AddWatchItem(ctx, WatchItem{Kind: "movie", Title: "Ronin", Year: 1998}); err != nil {
		t.Fatal(err)
	}
	return st, m
}

func count(t *testing.T, st *Store, q string) int {
	var n int
	if err := st.DB.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Purging some people erases only their rows, and leaves household data.
func TestPurgeSomePeople(t *testing.T) {
	st, _ := purgeFixture(t)
	ctx := context.Background()
	all := []string{"history", "ratings", "dropped", "watchlist"}
	counts, err := st.PurgeCounts(ctx, []string{"sam", "kim"}, all)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"history": 3, "ratings": 2, "dropped": 2}
	for _, c := range counts {
		if c.Key == "watchlist" {
			if !c.Skipped || c.Rows != 0 {
				t.Errorf("watchlist for some people: %+v", c)
			}
			continue
		}
		if c.Rows != want[c.Key] {
			t.Errorf("%s would erase %d, want %d", c.Key, c.Rows, want[c.Key])
		}
	}
	done, err := st.Purge(ctx, []string{"sam", "kim"}, all, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done["history"] != 3 || done["ratings"] != 2 || done["watchlist"] != 0 {
		t.Fatalf("purged %v", done)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM plays`); n != 1 {
		t.Errorf("%d plays left, want lee's 1", n)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM watch_items WHERE removed_at IS NULL`); n != 1 {
		t.Errorf("the household watchlist was touched: %d left", n)
	}
}

// Purging everyone, everything, empties every section.
func TestPurgeEveryone(t *testing.T) {
	st, _ := purgeFixture(t)
	ctx := context.Background()
	var keys []string
	for _, s := range PurgeSections {
		keys = append(keys, s.Key)
	}
	if _, err := st.Purge(ctx, nil, keys, nil); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`SELECT COUNT(*) FROM plays`, `SELECT COUNT(*) FROM ratings`, `SELECT COUNT(*) FROM dropped_shows`, `SELECT COUNT(*) FROM watch_items`} {
		if n := count(t, st, q); n != 0 {
			t.Errorf("%s: %d left", q, n)
		}
	}
}

// Duplicates keep the first play of each run and stay removed.
func TestDuplicatePlays(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 0)
	// Recording skips near repeats, but imports and merges have left some.
	add := func(user string, d time.Duration) {
		if _, err := st.DB.Exec(`INSERT INTO plays(media_id,user,watched_at,source) VALUES(?,?,?,'test')`, m.ID, user, at.Add(d).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []time.Duration{0, 20 * time.Minute, 50 * time.Minute, 30 * 24 * time.Hour} {
		add("sam", d)
	}
	add("kim", 5*time.Minute)
	dups, err := st.DuplicatePlays(ctx, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(dups) != 2 || dups[0].KeptAt != at.Unix() {
		t.Fatalf("duplicates: %+v", dups)
	}
	if only, _ := st.DuplicatePlays(ctx, []string{"kim"}, time.Hour); len(only) != 0 {
		t.Fatalf("kim has no duplicates: %+v", only)
	}
	ids := []int64{dups[0].ID, dups[1].ID}
	if n, err := st.RemovePlays(ctx, ids); err != nil || n != 2 {
		t.Fatalf("removed %d, %v", n, err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM plays WHERE user='sam'`); n != 2 {
		t.Errorf("sam has %d plays, want the first and the one a month later", n)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM removed_plays`); n != 2 {
		t.Errorf("%d tombstones, want 2", n)
	}
}
