package core

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestJobWords(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{kindCount("movie", 1), "movie"}, {kindCount("movie", 60), "movies"}, {kindCount("series", 2), "series"},
		{kindCount("movie", 0), "movies"}, {deletedText(0), "nothing deleted"}, {deletedText(2), "deleted 2"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// Steam sends January 2, 1970 for a game it has no date for.
func TestSteamsNoDateIsNoDate(t *testing.T) {
	srv := httptest.NewServer(&fakeShelf{t: t, steamMinutes: 1, steamLast: 86400})
	defer srv.Close()
	e, st := shelfEngine(t, config.ShelfConfig{SteamURL: srv.URL, SteamKey: "steam-secret", SteamID: "765"})
	ctx := context.Background()
	if _, err := e.syncSteam(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	items, err := st.ShelfItems(ctx, store.ShelfQuery{Type: "game", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.LastActivity != 0 {
			t.Errorf("%s was last played %s", it.Title, time.Unix(it.LastActivity, 0))
		}
	}
	if len(items) == 0 {
		t.Error("no games were read")
	}
}
