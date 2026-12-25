package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

func (f *fakePlex) wrote() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.writes...)
}

func (f *fakePlex) set(key, field string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[key][field] = v
}

func TestARatingGoesToPlexAtOnce(t *testing.T) {
	ctx := context.Background()
	f := newFakePlex("srvA")
	// The same film in a second library, and another film with its name.
	f.add(map[string]any{"ratingKey": "12", "type": "movie", "title": "Heat", "year": 1995, "librarySectionID": 1, "librarySectionTitle": "Movies"})
	f.add(map[string]any{"ratingKey": "13", "type": "movie", "title": "Heat", "year": 1986, "librarySectionID": 1, "librarySectionTitle": "Movies"})
	e, st, _ := testEngine(t, f, nil)
	if err := e.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	var told []string
	e.OnPlexRating(func(user string, owner bool, key string) {
		if owner {
			told = append(told, user+" "+key)
		}
	})
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	st.UpsertMedia(ctx, &heat)
	rate := func(user string, v float64) string {
		t.Helper()
		if _, err := e.RateTitle(ctx, heat.ID, user, v); err != nil {
			t.Fatal(err)
		}
		return e.RateInPlex(ctx, heat.ID, user, v)
	}

	if got := rate("alice", 7.5); got != PlexTook {
		t.Fatalf("got %q", got)
	}
	w := strings.Join(f.wrote(), "\n")
	if strings.Count(w, "/:/rate") != 2 || !strings.Contains(w, "key=10&rating=7.5 ownertok") || !strings.Contains(w, "key=12&rating=7.5 ownertok") {
		t.Fatalf("both copies, not the other film, with the owner's sign-in:\n%s", w)
	}
	if len(told) != 2 || told[0] != "alice 10" {
		t.Errorf("Frontarr should hear of it: %v", told)
	}
	if len(e.waitingRatings(ctx)) != 0 {
		t.Error("nothing should wait")
	}

	// Someone else's goes with their own sign-in.
	if got := rate("bob", 4); got != PlexTook {
		t.Fatalf("got %q", got)
	}
	last := f.wrote()
	if l := last[len(last)-1]; !strings.Contains(l, "rating=4") || strings.Contains(l, "ownertok") {
		t.Errorf("bob's rating must use bob's sign-in: %s", l)
	}
	// Nobody Plex knows by that name: nothing is sent.
	n := len(last)
	if got := rate("stranger", 5); got != "" || len(f.wrote()) != n {
		t.Errorf("a stranger's rating stays here: %q", got)
	}

	// Clearing clears it there too.
	if got := rate("alice", 0); got != PlexTook || !strings.Contains(strings.Join(f.wrote()[n:], "\n"), "rating=-1") {
		t.Errorf("clear: %q %v", got, f.wrote()[n:])
	}

	// A title Plex doesn't have.
	other := model.Media{Kind: model.Movie, Title: "Elsewhere", Year: 2001}
	st.UpsertMedia(ctx, &other)
	if got := e.RateInPlex(ctx, other.ID, "alice", 6); got != PlexMissing || len(e.waitingRatings(ctx)) != 0 {
		t.Errorf("not in Plex: %q", got)
	}
}

// awayPlex can stop answering.
type awayPlex struct {
	*fakePlex
	away atomic.Bool
}

func (p *awayPlex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.away.Load() {
		http.Error(w, "away", http.StatusBadGateway)
		return
	}
	p.fakePlex.ServeHTTP(w, r)
}

func TestARatingWaitsForPlex(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	old := rateRetry
	rateRetry = 50 * time.Millisecond
	f := newFakePlex("srvA")
	p := &awayPlex{fakePlex: f}
	srv := httptest.NewServer(p)
	defer srv.Close()
	e, st, _ := testEngine(t, f, nil)
	e.plex = plex.NewClient(srv.URL, "ownertok")
	e.plex.PlexTV = srv.URL
	if err := e.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	st.UpsertMedia(ctx, &heat)
	rate := func(v float64) string {
		e.RateTitle(ctx, heat.ID, "alice", v)
		return e.RateInPlex(ctx, heat.ID, "alice", v)
	}

	p.away.Store(true)
	if rate(6) != PlexLater || rate(8) != PlexLater {
		t.Fatal("it should wait while Plex is away")
	}
	if w := e.waitingRatings(ctx); len(w) != 1 || w[0].Rating != 8 {
		t.Fatalf("only the newest waits: %+v", w)
	}
	p.away.Store(false)

	// Reading Plex's older rating (9) meanwhile must not undo the new one.
	if _, err := e.SyncRatings(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	e.RatingFromPlex(ctx, "alice", "10")
	if r := st.Rating(ctx, heat.ID, "alice"); r != 8 {
		t.Fatalf("the waiting rating was undone: %v", r)
	}

	// After a restart it is still there, and goes out by itself.
	e.rates.loaded, e.rates.waiting = false, nil
	done := make(chan struct{})
	go func() { e.RunPlexRatings(ctx); close(done) }()
	until(t, "the kept rating sent", func() bool {
		return strings.Contains(strings.Join(f.wrote(), "\n"), "rating=8") && len(e.waitingRatings(ctx)) == 0
	})
	if strings.Contains(strings.Join(f.wrote(), "\n"), "rating=6") {
		t.Error("the older one must not be sent")
	}
	stop()
	<-done
	rateRetry = old

	// Rated again in Plex while one waited: Plex's is newer, and is taken here.
	ctx = context.Background()
	w := waitingRating{User: "alice", Media: heat.ID, Rating: 3, At: time.Now().Add(-time.Hour).Unix()}
	e.rates.waiting[w.id()] = w
	f.set("10", "userRating", 5.0)
	f.set("10", "lastRatedAt", time.Now().Unix())
	before := len(f.wrote())
	e.sendWaiting(ctx)
	if len(f.wrote()) != before || st.Rating(ctx, heat.ID, "alice") != 5 || len(e.waitingRatings(ctx)) != 0 {
		t.Errorf("Plex's newer rating should win: %v here, writes %v", st.Rating(ctx, heat.ID, "alice"), f.wrote()[before:])
	}

	// Cleared in Frontarr: Plex has none, so it goes here too.
	f.set("10", "userRating", 0)
	if err := e.RatingFromPlex(ctx, "alice", "10"); err != nil || st.Rating(ctx, heat.ID, "alice") != 0 {
		t.Errorf("a rating cleared in Plex is cleared here: %v", err)
	}
}
