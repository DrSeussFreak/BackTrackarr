package core

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A title TMDB has no page for is not asked about again on every load.
func TestTMDBFailuresAreRemembered(t *testing.T) {
	var hits atomic.Int64
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer tmdb.Close()
	cfg := &config.Config{TMDBKey: "k", TMDBURL: tmdb.URL, DataDir: t.TempDir()}
	eng, _, _ := testEngine(t, newFakePlex("srvA"), cfg)
	ctx := context.Background()
	for range 3 {
		if info := eng.tmdbTitleInfo(ctx, "movie", 424242); !info.Empty() {
			t.Fatalf("nothing to find: %+v", info)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("TMDB asked %d times about a title it doesn't have", n)
	}
	// Another title is still asked about.
	eng.tmdbTitleInfo(ctx, "movie", 1)
	if n := hits.Load(); n != 2 {
		t.Fatalf("other titles: %d", n)
	}
	// A request cut short by the page is not held against TMDB.
	cut, cancel := context.WithCancel(ctx)
	cancel()
	eng.tmdbTitleInfo(cut, "movie", 2)
	eng.tmdbTitleInfo(ctx, "movie", 2)
	if n := hits.Load(); n != 3 {
		t.Fatalf("after a cancelled ask: %d", n)
	}
}

// A page waits for a slow service only up to its budget; the answer still
// arrives behind it.
func TestBudgetedStopsWaiting(t *testing.T) {
	finished := make(chan struct{})
	start := time.Now()
	got := budgeted(context.Background(), 50*time.Millisecond, func(ctx context.Context) string {
		defer close(finished)
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			t.Error("the work behind the page should not be cut short")
		}
		return "late"
	})
	if got != "" || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("waited %v for %q", time.Since(start), got)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the work never finished")
	}
	if got := budgeted(context.Background(), time.Second, func(context.Context) int { return 7 }); got != 7 {
		t.Fatalf("in time: %d", got)
	}
}

// The Plex server's account names are read once and kept, not asked for on
// every page. Only GETs reach Plex.
func TestPlexAccountsAreCached(t *testing.T) {
	f := newFakePlex("srvA")
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/accounts" {
			asked.Add(1)
		}
		f.ServeHTTP(w, r)
	}))
	defer srv.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	px := plex.NewClient(srv.URL, "ownertok")
	eng := New(context.Background(), &config.Config{}, st, px, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	for range 5 {
		if u := eng.defaultUser(ctx); u != "alice" {
			t.Fatalf("default user: %q", u)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Fatalf("/accounts asked %d times", n)
	}
	// An hour on, the kept names are still used while new ones are read
	// behind the page.
	eng.accounts.mu.Lock()
	eng.accounts.at = time.Now().Add(-2 * accountsFor)
	eng.accounts.mu.Unlock()
	if u := eng.defaultUser(ctx); u != "alice" {
		t.Fatalf("stale default user: %q", u)
	}
	deadline := time.Now().Add(5 * time.Second)
	for asked.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := asked.Load(); n != 2 {
		t.Fatalf("refresh: asked %d times", n)
	}
	f.mu.Lock()
	writes := len(f.writes)
	f.mu.Unlock()
	if writes != 0 {
		t.Fatal("reading accounts must never write to Plex")
	}
}
