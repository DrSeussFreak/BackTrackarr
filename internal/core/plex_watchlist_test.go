package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// fakePlexTV stands in for discover.provider.plex.tv and
// metadata.provider.plex.tv. The real plex.tv is never called.
type fakePlexTV struct {
	t       *testing.T
	mu      sync.Mutex
	catalog []fakeOnline    // what search can find
	on      map[string]bool // the owner's Plex watchlist
	added   []string
	calls   []string // "METHOD path"
	tokens  map[string]bool
}

type fakeOnline struct {
	key, typ, title string
	year            int
	guids           []string
	guidsInSearch   bool // otherwise only the details page has them
}

func (f *fakePlexTV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.tokens[r.Header.Get("X-Plex-Token")] = true
	if strings.Contains(strings.ToLower(r.URL.Path), "remove") || r.Method == http.MethodDelete {
		f.t.Errorf("the push must never remove anything: %s %s", r.Method, r.URL)
	}
	item := func(o fakeOnline, guids bool) map[string]any {
		m := map[string]any{"ratingKey": o.key, "guid": "plex://" + o.typ + "/" + o.key, "type": o.typ, "title": o.title, "year": o.year}
		if guids {
			var g []map[string]string
			for _, id := range o.guids {
				g = append(g, map[string]string{"id": id})
			}
			m["Guid"] = g
		}
		return m
	}
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/library/sections/watchlist/all":
		start, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Start"))
		size, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Size"))
		var all []map[string]any
		for _, o := range f.catalog {
			if f.on[o.key] {
				all = append(all, item(o, false))
			}
		}
		page := all[min(start, len(all)):min(start+size, len(all))]
		answer(mc(map[string]any{"totalSize": len(all), "Metadata": page}))
	case r.Method == http.MethodGet && r.URL.Path == "/library/search":
		q := r.URL.Query()
		typ := "movie"
		if q.Get("searchTypes") == "tv" {
			typ = "show"
		}
		var res []map[string]any
		for _, o := range f.catalog {
			if o.typ == typ && strings.Contains(strings.ToLower(o.title), strings.ToLower(q.Get("query"))) {
				res = append(res, map[string]any{"Metadata": item(o, o.guidsInSearch)})
			}
		}
		answer(mc(map[string]any{"SearchResults": []map[string]any{{"id": "external", "SearchResult": res}}}))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/library/metadata/"):
		key := strings.TrimPrefix(r.URL.Path, "/library/metadata/")
		for _, o := range f.catalog {
			if o.key == key {
				answer(mc(map[string]any{"Metadata": []map[string]any{item(o, true)}}))
				return
			}
		}
		http.NotFound(w, r)
	case r.Method == http.MethodPut && r.URL.Path == "/actions/addToWatchlist":
		key := r.URL.Query().Get("ratingKey")
		f.added = append(f.added, key)
		f.on[key] = true
	default:
		f.t.Errorf("unexpected plex.tv call %s %s", r.Method, r.URL)
		http.Error(w, "no", http.StatusBadRequest)
	}
}

func (f *fakePlexTV) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added, f.calls = nil, nil
}

func (f *fakePlexTV) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func newPlexTVTest(t *testing.T, cfg *config.Config) (*Engine, *store.Store, *fakePlexTV) {
	t.Helper()
	f := &fakePlexTV{t: t, on: map[string]bool{}, tokens: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	oldD, oldM, oldE, oldCap := plexDiscoverURL, plexMetadataURL, plexDiscoverEvery, plexWatchlistMaxAdds
	plexDiscoverURL, plexMetadataURL, plexDiscoverEvery = srv.URL, srv.URL, 0
	t.Cleanup(func() {
		plexDiscoverURL, plexMetadataURL, plexDiscoverEvery, plexWatchlistMaxAdds = oldD, oldM, oldE, oldCap
	})
	eng, st, _ := testEngine(t, newFakePlex("srvA"), cfg)
	return eng, st, f
}

func addWatch(t *testing.T, st *store.Store, it store.WatchItem, at int64) int64 {
	t.Helper()
	it.AddedAt = at
	id, _, err := st.AddWatchItem(context.Background(), it)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPlexWatchlistPushIsGated(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		cfg  config.Config
		want error
	}{
		{"writes off", config.Config{PlexAllowWrites: false, PlexWatchlist: true}, plex.ErrReadOnly},
		{"setting off", config.Config{PlexAllowWrites: true, PlexWatchlist: false}, ErrPlexWatchlistOff},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := c.cfg
			eng, st, f := newPlexTVTest(t, &cfg)
			f.catalog = []fakeOnline{{key: "k1", typ: "movie", title: "Heat", year: 1995, guids: []string{"imdb://tt0113277"}, guidsInSearch: true}}
			addWatch(t, st, store.WatchItem{Kind: "movie", Title: "Heat", Year: 1995, IMDB: "tt0113277"}, 1)
			if _, err := eng.PushWatchlistToPlex(ctx, noReport); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if eng.PlexWatchlistOn() || eng.StartPlexWatchlistPush() {
				t.Fatal("the push must not start while gated")
			}
			if n := f.callCount(); n != 0 {
				t.Fatalf("plex.tv was called %d times while gated: %v", n, f.calls)
			}
		})
	}
}

func TestPlexWatchlistPushAddsOnlyWhatIsMissing(t *testing.T) {
	ctx := context.Background()
	eng, st, f := newPlexTVTest(t, &config.Config{PlexAllowWrites: true, PlexWatchlist: true})
	f.catalog = []fakeOnline{
		{key: "heat", typ: "movie", title: "Heat", year: 1995, guids: []string{"imdb://tt0113277"}, guidsInSearch: true},
		// Same title, wrong film: the ids must decide.
		{key: "heat-other", typ: "movie", title: "Heat", year: 1995, guids: []string{"imdb://tt9999999"}},
		{key: "ronin", typ: "movie", title: "Ronin", year: 1998, guids: []string{"imdb://tt0122690", "tmdb://8195"}},
		{key: "lost", typ: "show", title: "Lost", year: 2004, guids: []string{"tvdb://73739"}},
	}
	f.on["heat"] = true // already on the Plex watchlist
	addWatch(t, st, store.WatchItem{Kind: "movie", Title: "Heat", Year: 1995, IMDB: "tt0113277"}, 1)
	roninID := addWatch(t, st, store.WatchItem{Kind: "movie", Title: "Ronin", Year: 1998, TMDB: 8195}, 2)
	addWatch(t, st, store.WatchItem{Kind: "show", Title: "Lost", Year: 2004, TVDB: 73739}, 3)
	addWatch(t, st, store.WatchItem{Kind: "movie", Title: "Not On Plex", Year: 2001, IMDB: "tt0000001"}, 4)
	// Another list is not the watchlist: it is never pushed.
	lid, _ := st.CreateWatchList(ctx, "Halloween", "web")
	addWatch(t, st, store.WatchItem{ListID: lid, Kind: "movie", Title: "Heat", Year: 1995}, 5)

	res, err := eng.PushWatchlistToPlex(ctx, noReport)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 2 || res.Already != 1 || res.NotFound != 1 || res.Left != 0 || res.Failed != 0 {
		t.Fatalf("summary: %+v", res)
	}
	if strings.Join(f.added, ",") != "ronin,lost" {
		t.Fatalf("added %v, want ronin and lost only", f.added)
	}
	if len(res.Missing) != 1 || res.Missing[0] != "Not On Plex (2001)" {
		t.Fatalf("not found list: %v", res.Missing)
	}
	if last := eng.LastPlexWatchlistRun(ctx); last == nil || last.Added != 2 || len(last.Missing) != 1 {
		t.Fatalf("saved summary: %+v", last)
	}
	if len(f.tokens) != 1 || !f.tokens["ownertok"] {
		t.Fatalf("only the owner's token may be used: %v", f.tokens)
	}

	// Removed here: it stays on Plex. Removed on Plex: not added back.
	f.reset()
	if _, err := st.RemoveWatchItem(ctx, roninID); err != nil {
		t.Fatal(err)
	}
	delete(f.on, "lost")
	res, err = eng.PushWatchlistToPlex(ctx, noReport)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.added) != 0 || res.Added != 0 || res.Already != 2 || res.NotFound != 1 {
		t.Fatalf("second run added %v: %+v", f.added, res)
	}
	if !f.on["ronin"] {
		t.Fatal("a title removed in BackTrackarr must stay on Plex")
	}
	// Matches and not-founds are remembered: only the watchlist is read again.
	for _, c := range f.calls {
		if c != "GET /library/sections/watchlist/all" {
			t.Fatalf("second run should only read the watchlist, got %v", f.calls)
		}
	}
}

func TestPlexWatchlistPushCapContinuesNextRun(t *testing.T) {
	ctx := context.Background()
	eng, st, f := newPlexTVTest(t, &config.Config{PlexAllowWrites: true, PlexWatchlist: true})
	plexWatchlistMaxAdds = 2
	for i := 1; i <= 5; i++ {
		n := strconv.Itoa(i)
		f.catalog = append(f.catalog, fakeOnline{key: "m" + n, typ: "movie", title: "Film " + n, year: 2000 + i,
			guids: []string{"imdb://tt100000" + n}, guidsInSearch: true})
		addWatch(t, st, store.WatchItem{Kind: "movie", Title: "Film " + n, Year: 2000 + i, IMDB: "tt100000" + n}, int64(i))
	}
	want := [][]string{{"m1", "m2"}, {"m3", "m4"}, {"m5"}}
	left := []int{3, 1, 0}
	for run := range want {
		f.reset()
		res, err := eng.PushWatchlistToPlex(ctx, noReport)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(f.added, ",") != strings.Join(want[run], ",") || res.Left != left[run] {
			t.Fatalf("run %d added %v left %d; want %v left %d", run+1, f.added, res.Left, want[run], left[run])
		}
		if last := eng.LastPlexWatchlistRun(ctx); last == nil || last.Left != left[run] {
			t.Fatalf("run %d saved: %+v", run+1, last)
		}
	}
	if len(f.on) != 5 {
		t.Fatalf("all five should be on Plex now: %v", f.on)
	}
}
