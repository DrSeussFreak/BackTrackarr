package web

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func plexPushServer(t *testing.T, cfg *config.Config) (*store.Store, *client) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	px := plex.NewClient("http://127.0.0.1:1", "ownertok") // never reached: these tests start no push
	h := New(cfg, st, core.New(context.Background(), cfg, st, px, nil, log), log).Handler()
	return st, newClient(t, h, "10.0.0.9")
}

func TestWatchlistPageShowsPlexPush(t *testing.T) {
	ctx := context.Background()
	st, c := plexPushServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80, PlexAllowWrites: true, PlexWatchlist: true})
	st.SetKV(ctx, "plexwl|last", `{"at":1700000000,"added":3,"already":7,"not_found":2,"missing":["Odd Film (1999)","Rare Show"]}`)
	body := c.get("/watchlist").Body.String()
	for _, want := range []string{"Also added to your Plex watchlist", "Removing a title here leaves it on Plex", "added 3, already there 7, not found 2",
		"Not found on Plex (2)", "Odd Film (1999)", "Rare Show", `action="/watchlist/plex"`} {
		if !strings.Contains(body, want) {
			t.Errorf("watchlist page should show %q", want)
		}
	}
	lid, _ := st.CreateWatchList(ctx, "Halloween", "web")
	if other := c.get("/lists/" + strconv.FormatInt(lid, 10)).Body.String(); strings.Contains(other, "Also on your Plex watchlist") {
		t.Error("other lists aren't pushed, so they don't show the box")
	}
}

func TestWatchlistPlexPushGatedInPage(t *testing.T) {
	_, c := plexPushServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80, PlexWatchlist: true})
	body := c.get("/watchlist").Body.String()
	if !strings.Contains(body, "changes to Plex are off") || strings.Contains(body, `action="/watchlist/plex"`) {
		t.Fatal("with writes off the page should say so and offer no button")
	}
	if w := c.form("/watchlist/plex", url.Values{}); w.Code != 303 {
		t.Fatalf("post: %d", w.Code)
	}
	if body := c.get("/watchlist").Body.String(); !strings.Contains(body, "Nothing was added") {
		t.Fatal("pressing it with writes off should explain why nothing happened")
	}

	_, off := plexPushServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80, PlexAllowWrites: true})
	if strings.Contains(off.get("/watchlist").Body.String(), "Plex watchlist") {
		t.Fatal("with the setting off the page shows nothing about it")
	}
}
