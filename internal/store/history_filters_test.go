package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// A few movies among many songs: the movie filter and a search go by title,
// everything else walks plays newest first. Both ways must page the same rows.
func TestHistoryFiltersPageTheSameEitherWay(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	n := 0
	play := func(m *model.Media, user string) {
		t.Helper()
		if m.ID == 0 {
			if err := st.UpsertMedia(ctx, m); err != nil {
				t.Fatal(err)
			}
		}
		n++
		if ok, err := st.RecordPlay(ctx, m.ID, user, base.Add(time.Duration(n)*time.Hour), "test", "", false); !ok || err != nil {
			t.Fatalf("play %d: %v %v", n, ok, err)
		}
	}
	var movies []*model.Media
	for i := 0; i < 4; i++ {
		movies = append(movies, &model.Media{Kind: "movie", Title: fmt.Sprintf("Heist %d", i), Year: 2000 + i})
	}
	songs := []*model.Media{}
	for i := 0; i < 100; i++ {
		songs = append(songs, &model.Media{Kind: "track", Title: fmt.Sprintf("Song %d", i), ShowTitle: "Band"})
	}
	for round := 0; round < 8; round++ {
		for _, s := range songs {
			play(s, "alice")
		}
		play(movies[round%4], []string{"alice", "bob"}[round%2])
	}

	if !st.historyFromTitles(ctx, HistoryQuery{Kind: "movie", Limit: 5}) {
		t.Fatal("rare movies should be found by title")
	}
	if st.historyFromTitles(ctx, HistoryQuery{Kind: "track", Limit: 5}) {
		t.Fatal("common songs should be found by walking plays")
	}

	// every play, oldest last, straight from the table: what paging must match
	var all []PlayRow
	for q := (HistoryQuery{Limit: 500}); ; {
		rows, err := st.History(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, rows...)
		if len(rows) < q.Limit {
			break
		}
		q.BeforeTS, q.BeforeID = rows[len(rows)-1].WatchedAt, rows[len(rows)-1].ID
	}
	if len(all) != n {
		t.Fatalf("all: %d of %d", len(all), n)
	}
	cases := []struct {
		name string
		q    HistoryQuery
		keep func(PlayRow) bool
	}{
		{"movies", HistoryQuery{Kind: "movie"}, func(p PlayRow) bool { return p.Media.Kind == "movie" }},
		{"songs", HistoryQuery{Kind: "track"}, func(p PlayRow) bool { return p.Media.Kind == "track" }},
		{"bob", HistoryQuery{User: "bob"}, func(p PlayRow) bool { return p.User == "bob" }},
		{"bob's movies", HistoryQuery{User: "bob", Kind: "movie"}, func(p PlayRow) bool { return p.User == "bob" && p.Media.Kind == "movie" }},
		{"search", HistoryQuery{Search: "heist 2"}, func(p PlayRow) bool { return p.Media.Title == "Heist 2" }},
		{"search a band", HistoryQuery{Search: "band", User: "alice"}, func(p PlayRow) bool { return p.Media.ShowTitle == "Band" }},
		{"nobody", HistoryQuery{User: "nobody"}, func(PlayRow) bool { return false }},
		{"no such title", HistoryQuery{Search: "zzz"}, func(PlayRow) bool { return false }},
	}
	for _, c := range cases {
		var want []int64
		for _, p := range all {
			if c.keep(p) {
				want = append(want, p.ID)
			}
		}
		var got []int64
		q := c.q
		q.Limit = 5
		for {
			rows, err := st.History(ctx, q)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			for _, r := range rows {
				got = append(got, r.ID)
			}
			if len(rows) < q.Limit {
				break
			}
			q.BeforeTS, q.BeforeID = rows[len(rows)-1].WatchedAt, rows[len(rows)-1].ID
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: got %d rows %v, want %d rows %v", c.name, len(got), got, len(want), want)
		}
	}
}
