package core

import (
	"context"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestPlexWatchlistPull(t *testing.T) {
	ctx := context.Background()
	eng, st, f := newPlexTVTest(t, &config.Config{})
	f.catalog = []fakeOnline{
		{key: "heat", typ: "movie", title: "Heat", year: 1995},
		{key: "ronin", typ: "movie", title: "Ronin", year: 1998},
		{key: "lost", typ: "show", title: "Lost", year: 2004},
		{key: "alien", typ: "movie", title: "Alien", year: 1979},
	}
	f.on["heat"], f.on["ronin"] = true, true
	// Ronin was on the watchlist here and removed on purpose: the first run
	// must not bring it back.
	id := addWatch(t, st, store.WatchItem{Kind: "movie", Title: "Ronin", Year: 1998}, 1)
	if _, err := st.RemoveWatchItem(ctx, id); err != nil {
		t.Fatal(err)
	}
	n, err := eng.PullPlexWatchlist(ctx)
	if err != nil || n != 1 {
		t.Fatal("first run:", n, err)
	}
	if !st.WatchItemListed(ctx, 0, "movie", "Heat", 1995) {
		t.Fatal("Heat wasn't added")
	}
	// Later runs add what newly appears on Plex's watchlist, and nothing twice.
	f.on["lost"] = true
	_ = st.SetKV(ctx, plexWatchlistSentKV+"alien", "1")
	f.on["alien"] = true // this app put it there
	if n, err := eng.PullPlexWatchlist(ctx); err != nil || n != 1 || !st.WatchItemListed(ctx, 0, "show", "Lost", 2004) {
		t.Fatal("second run:", n, err)
	}
	if st.WatchItemListed(ctx, 0, "movie", "Alien", 1979) {
		t.Fatal("a title this app sent to Plex came back")
	}
	if n, _ := eng.PullPlexWatchlist(ctx); n != 0 {
		t.Fatal("added again:", n)
	}
	for _, c := range f.calls {
		if c != "GET /library/sections/watchlist/all" {
			t.Fatal("the pull must only read:", c)
		}
	}
}
