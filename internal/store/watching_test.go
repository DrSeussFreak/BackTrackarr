package store

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestWatchlistAddRemoveAndWatched(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	ep := model.Media{Kind: model.Episode, ShowTitle: "Andor", Season: 1, Episode: 1, Title: "Kassa"}
	for _, m := range []*model.Media{&heat, &ep} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	st.RecordPlay(ctx, heat.ID, "sam", time.Unix(1700000000, 0), "plex", "", false)
	st.RecordPlay(ctx, ep.ID, "sam", time.Unix(1700000100, 0), "plex", "", false)

	if _, _, err := st.AddWatchItem(ctx, WatchItem{Kind: "movie", Title: "  "}); err != ErrBadWatchItem {
		t.Fatalf("an empty title must be refused, got %v", err)
	}
	id, added, err := st.AddWatchItem(ctx, WatchItem{Kind: "movie", Title: "Heat", Year: 1995})
	if err != nil || !added {
		t.Fatalf("add: %v %v", added, err)
	}
	if _, again, _ := st.AddWatchItem(ctx, WatchItem{Kind: "movie", Title: "heat", Year: 1995}); again {
		t.Fatal("the same title twice must not be added twice")
	}
	st.AddWatchItem(ctx, WatchItem{Kind: "show", Title: "Andor"})
	st.AddWatchItem(ctx, WatchItem{Kind: "movie", Title: "Arrival", Year: 2016})

	items, err := st.WatchItems(ctx, 0, "sam")
	if err != nil || len(items) != 3 {
		t.Fatalf("items: %v %+v", err, items)
	}
	got := map[string]WatchItem{}
	for _, it := range items {
		got[it.Title] = it
	}
	if got["Heat"].Plays != 1 || got["Heat"].MediaID != heat.ID {
		t.Errorf("Heat should be found and watched: %+v", got["Heat"])
	}
	if got["Andor"].Plays != 1 || got["Arrival"].Plays != 0 {
		t.Errorf("watched ticks: %+v", got)
	}
	if other, _ := st.WatchItems(ctx, 0, "kim"); other[0].Plays+other[1].Plays+other[2].Plays != 0 {
		t.Error("kim watched nothing")
	}
	if st.WatchItemID(ctx, 0, "movie", "Heat", 0) != id {
		t.Error("WatchItemID should find Heat by title alone")
	}

	if ok, _ := st.RemoveWatchItem(ctx, id); !ok {
		t.Fatal("remove")
	}
	if ok, _ := st.RemoveWatchItem(ctx, id); ok {
		t.Error("removing twice should say it was already gone")
	}
	if st.WatchItemID(ctx, 0, "movie", "Heat", 1995) != 0 {
		t.Error("a removed title is not on the list")
	}
	if back, added, _ := st.AddWatchItem(ctx, WatchItem{Kind: "movie", Title: "Heat", Year: 1995}); !added || back != id {
		t.Error("adding a removed title again should bring it back")
	}

	// Lists hold their own titles; deleting one leaves the watchlist alone.
	lid, err := st.CreateWatchList(ctx, " Halloween ", "")
	if err != nil {
		t.Fatal(err)
	}
	if same, _ := st.CreateWatchList(ctx, "halloween", ""); same != lid {
		t.Error("list names are case-insensitive")
	}
	st.AddWatchItem(ctx, WatchItem{ListID: lid, Kind: "movie", Title: "Heat", Year: 1995})
	lists, _ := st.WatchLists(ctx)
	if len(lists) != 1 || lists[0].Name != "Halloween" || lists[0].Count != 1 {
		t.Fatalf("lists: %+v", lists)
	}
	if err := st.DeleteWatchList(ctx, 0); err == nil {
		t.Error("the watchlist itself can't be deleted")
	}
	if err := st.DeleteWatchList(ctx, lid); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.WatchListByID(ctx, lid); ok {
		t.Error("deleted list still there")
	}
	if items, _ := st.WatchItems(ctx, 0, ""); len(items) != 3 {
		t.Errorf("the watchlist should be untouched, got %d", len(items))
	}
}

func TestParseWatchRecord(t *testing.T) {
	for _, c := range []struct {
		name, fallback, raw string
		want                WatchItem
		list                string
	}{
		{"trakt movie", "", `{"rank":1,"listed_at":"2024-01-01T00:00:00.000Z","type":"movie","movie":{"title":"Heat","year":1995,"ids":{"trakt":1,"imdb":"tt0113277","tmdb":949}}}`,
			WatchItem{Kind: "movie", Title: "Heat", Year: 1995, IMDB: "tt0113277", TMDB: 949}, ""},
		{"simkl show", "", `{"status":"plantowatch","show":{"title":"Andor","year":2022,"ids":{"simkl":5,"tvdb":393189}}}`,
			WatchItem{Kind: "show", Title: "Andor", Year: 2022, TVDB: 393189}, ""},
		{"simkl anime", "", `{"anime":{"title":"Frieren","year":2023}}`, WatchItem{Kind: "show", Title: "Frieren", Year: 2023}, ""},
		{"mdblist list", "", `{"list":"Halloween","item":{"title":"Scream","mediatype":"movie","release_year":1996,"imdb_id":"tt0117571"}}`,
			WatchItem{Kind: "movie", Title: "Scream", Year: 1996, IMDB: "tt0117571"}, "Halloween"},
		{"mdblist show", "", `{"title":"Severance","mediatype":"show","release_year":2022}`, WatchItem{Kind: "show", Title: "Severance", Year: 2022}, ""},
		{"imdb csv", "", `{"Const":"tt0816692","Title":"Interstellar","Year":"2014","Title Type":"Movie"}`,
			WatchItem{Kind: "movie", Title: "Interstellar", Year: 2014, IMDB: "tt0816692"}, ""},
		{"fallback", "Arrival (2016)", `not json`, WatchItem{Kind: "movie", Title: "Arrival", Year: 2016}, ""},
	} {
		got, list, ok := ParseWatchRecord(c.fallback, []byte(c.raw))
		if !ok || got != c.want || list != c.list {
			t.Errorf("%s: got %+v %q %v, want %+v %q", c.name, got, list, ok, c.want, c.list)
		}
	}
	if _, _, ok := ParseWatchRecord("", []byte(`{}`)); ok {
		t.Error("a record with no title should be skipped")
	}
}

func TestSyncWatchImports(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.SaveImportExtra(ctx, "trakt-import", "watchlist", "Heat", []byte(`{"listed_at":"x","movie":{"title":"Heat","year":1995}}`))
	st.SaveImportExtra(ctx, "mdblist", "list", "Scream (1996)", []byte(`{"list":"Halloween","item":{"title":"Scream","mediatype":"movie","release_year":1996}}`))
	st.SaveImportExtra(ctx, "trakt-import", "comment", "Heat", []byte(`{"comment":"great"}`))
	n, err := st.SyncWatchImports(ctx)
	if err != nil || n != 2 {
		t.Fatalf("sync: %d %v", n, err)
	}
	wl, _ := st.WatchItems(ctx, 0, "")
	if len(wl) != 1 || wl[0].Title != "Heat" || wl[0].Source != "trakt" {
		t.Fatalf("watchlist: %+v", wl)
	}
	lists, _ := st.WatchLists(ctx)
	if len(lists) != 1 || lists[0].Name != "Halloween" || lists[0].Count != 1 || lists[0].Source != "mdblist" {
		t.Fatalf("lists: %+v", lists)
	}
	// Removed stays removed, even after another import.
	st.RemoveWatchItem(ctx, wl[0].ID)
	st.SaveImportExtra(ctx, "simkl-import", "watchlist", "Andor", []byte(`{"show":{"title":"Andor"}}`))
	if n, _ := st.SyncWatchImports(ctx); n != 1 {
		t.Fatalf("second sync should add only Andor, added %d", n)
	}
	wl, _ = st.WatchItems(ctx, 0, "")
	if len(wl) != 1 || wl[0].Title != "Andor" {
		t.Fatalf("after removing Heat: %+v", wl)
	}
	if n, _ := st.SyncWatchImports(ctx); n != 0 {
		t.Error("nothing new: nothing added")
	}
}

func TestCheckinsStore(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	st.UpsertMedia(ctx, &m)
	now := time.Now()
	id, err := st.AddCheckin(ctx, m.ID, "sam", now, now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	open, _ := st.OpenCheckins(ctx, "sam")
	if len(open) != 1 || open[0].Media.Title != "Heat" {
		t.Fatalf("open: %+v", open)
	}
	if due, _ := st.DueCheckins(ctx, now); len(due) != 0 {
		t.Error("not due yet")
	}
	if due, _ := st.DueCheckins(ctx, now.Add(3*time.Hour)); len(due) != 1 {
		t.Error("due after its running time")
	}
	if ok, _ := st.CloseCheckin(ctx, id, "done"); !ok {
		t.Fatal("close")
	}
	if ok, _ := st.CloseCheckin(ctx, id, "cancelled"); ok {
		t.Error("a check-in closes only once")
	}
	if open, _ := st.OpenCheckins(ctx, ""); len(open) != 0 {
		t.Error("closed check-ins aren't open")
	}
}

func TestSearchAndPlaysBetween(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	heated := model.Media{Kind: model.Movie, Title: "The Heat", Year: 2013}
	ep := model.Media{Kind: model.Episode, ShowTitle: "Heathers", Season: 1, Episode: 2, Title: "Heat Wave", DurationS: 1800}
	pct := model.Media{Kind: model.Movie, Title: "100% Wolf"}
	for _, m := range []*model.Media{&heat, &heated, &ep, &pct} {
		st.UpsertMedia(ctx, m)
	}
	st.RecordPlay(ctx, heated.ID, "sam", time.Date(2025, 3, 1, 20, 0, 0, 0, time.Local), "plex", "", false)
	st.RecordPlay(ctx, heated.ID, "sam", time.Date(2025, 3, 2, 20, 0, 0, 0, time.Local), "plex", "", false)
	st.RecordPlay(ctx, ep.ID, "kim", time.Date(2024, 12, 31, 22, 0, 0, 0, time.Local), "plex", "", false)

	hits, err := st.Search(ctx, "heat", 8)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string][]string{}
	for _, h := range hits {
		kinds[h.Kind] = append(kinds[h.Kind], h.Title)
	}
	if m := kinds["movie"]; len(m) != 2 || m[0] != "Heat" {
		t.Errorf("movies: titles starting with the words come first: %v", m)
	}
	if len(kinds["show"]) != 1 || len(kinds["episode"]) != 1 {
		t.Errorf("show and episode: %v", kinds)
	}
	if hits, _ := st.Search(ctx, "%", 8); len(hits) != 1 || hits[0].Title != "100% Wolf" {
		t.Errorf("%% must match itself only: %+v", hits)
	}
	if hits, _ := st.Search(ctx, " ", 8); hits != nil {
		t.Error("an empty search finds nothing")
	}

	plays, err := st.PlaysBetween(ctx, time.Date(2025, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), "")
	if err != nil || len(plays) != 2 || plays[0].Title != "The Heat" {
		t.Fatalf("2025 plays: %v %+v", err, plays)
	}
	if plays, _ := st.PlaysBetween(ctx, time.Date(2024, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2025, 1, 1, 0, 0, 0, 0, time.Local), "kim"); len(plays) != 1 || plays[0].Show != "Heathers" || plays[0].DurationS != 1800 {
		t.Fatalf("kim's 2024: %+v", plays)
	}
	if lo, hi := st.PlayYearRange(ctx); lo != 2024 || hi != 2025 {
		t.Errorf("year range %d-%d", lo, hi)
	}
}

// The bulk fill gives the same answers as checking each title on its own.
func TestFillWatchedAllMatchesOneByOne(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	media := []model.Media{
		{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}},
		{Kind: model.Movie, Title: "Heat", Year: 1986},
		{Kind: model.Movie, Title: "Dune", Year: 2021, IDs: model.IDs{TMDB: 438631}},
		{Kind: model.Movie, Title: "Nameless", Year: 0},
		{Kind: model.Episode, ShowTitle: "Andor", Season: 1, Episode: 1, Title: "Kassa", ShowIDs: model.IDs{TVDB: 393189}},
		{Kind: model.Episode, ShowTitle: "Andor (2022)", Season: 1, Episode: 2, Title: "That Would Be Me", ShowIDs: model.IDs{TVDB: 393189}},
		{Kind: model.Episode, ShowTitle: "Severance", Season: 1, Episode: 1, Title: "Good News"},
	}
	for i := range media {
		if err := st.UpsertMedia(ctx, &media[i]); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Unix(1700000000, 0)
	for i, m := range media {
		for j := 0; j <= i%3; j++ {
			st.RecordPlay(ctx, m.ID, []string{"sam", "kim"}[j%2], at.Add(time.Duration(i*10+j)*time.Minute), "plex", "", false)
		}
	}
	for _, it := range []WatchItem{
		{Kind: "movie", Title: "Heat", Year: 1995}, {Kind: "movie", Title: "Heat", Year: 1986}, {Kind: "movie", Title: "Heat"},
		{Kind: "movie", Title: "Something", IMDB: "tt0113277"}, {Kind: "movie", Title: "Dune", TMDB: 438631},
		{Kind: "movie", Title: "Nameless", Year: 2001}, {Kind: "movie", Title: "Arrival", Year: 2016},
		{Kind: "show", Title: "Andor"}, {Kind: "show", Title: "Andor (2022)", TVDB: 393189}, {Kind: "show", Title: "Severance"}, {Kind: "show", Title: "Nope"},
	} {
		st.AddWatchItem(ctx, it)
	}
	for _, user := range []string{"", "sam", "kim"} {
		bulk, err := st.WatchItems(ctx, 0, user)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range bulk {
			one := b
			one.MediaID, one.Plays = 0, 0
			st.fillWatched(ctx, &one, user)
			if one.Plays != b.Plays || (one.MediaID == 0) != (b.MediaID == 0) {
				t.Errorf("user %q, %s %q: one by one %d plays (media %d), bulk %d plays (media %d)", user, b.Kind, b.Title, one.Plays, one.MediaID, b.Plays, b.MediaID)
			}
		}
	}
}
