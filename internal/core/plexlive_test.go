package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("not in time: " + what)
}

// livePlex is a stand-in Plex that also has the live connection.
type livePlex struct {
	*fakePlex
	say    chan string // sent to the listener; "" drops the connection
	dials  atomic.Int32
	refuse atomic.Bool
	bad    atomic.Value // what was wrong with a connection, if anything
}

func (p *livePlex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/:/websockets/notifications" {
		switch r.URL.Path {
		case "/library/sections":
			json.NewEncoder(w).Encode(mc(map[string]any{"Directory": []any{map[string]any{"key": "2", "type": "show", "title": "TV"}}}))
			return
		case "/library/sections/2/all":
			p.mu.Lock()
			defer p.mu.Unlock()
			md := []any{}
			for _, it := range p.items {
				typ := map[string]string{"2": "show", "3": "season", "4": "episode"}[r.URL.Query().Get("type")]
				if title, _ := it["title"].(string); it["type"] == typ && strings.Contains(title, r.URL.Query().Get("title")) {
					md = append(md, it)
				}
			}
			n := len(md)
			if r.URL.Query().Get("X-Plex-Container-Size") == "0" {
				md = nil
			}
			json.NewEncoder(w).Encode(mc(map[string]any{"size": len(md), "totalSize": n, "Metadata": md}))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/library/metadata/") && !strings.HasSuffix(r.URL.Path, "/allLeaves") {
			p.mu.Lock()
			found := false
			for _, k := range strings.Split(strings.TrimPrefix(r.URL.Path, "/library/metadata/"), ",") {
				found = found || p.items[k] != nil
			}
			p.mu.Unlock()
			if !found { // as Plex answers
				http.NotFound(w, r)
				return
			}
		}
		p.fakePlex.ServeHTTP(w, r)
		return
	}
	p.dials.Add(1)
	if r.Header.Get("X-Plex-Token") == "" || strings.Contains(r.URL.RawQuery, "Token") {
		p.bad.Store("the token should be in a header only")
	}
	if p.refuse.Load() {
		http.Error(w, "no", http.StatusBadGateway)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context())
	for {
		select {
		case <-ctx.Done():
			return
		case s := <-p.say:
			if s == "" {
				return
			}
			_ = c.Write(ctx, websocket.MessageText, []byte(s))
		}
	}
}

func (p *livePlex) remove(k string) { p.mu.Lock(); delete(p.items, k); p.mu.Unlock() }
func (p *livePlex) put(m map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.add(m)
}

func timeline(item, state string) string {
	return `{"NotificationContainer":{"type":"timeline","TimelineEntry":[{"identifier":"com.plexapp.plugins.library","sectionID":"2","itemID":"` + item + `","type":4,"state":` + state + `}]}}`
}

func liveEngine(t *testing.T) (*Engine, *livePlex) {
	t.Helper()
	a, b, c := liveWaitMin, liveWaitMax, liveSettle
	liveWaitMin, liveWaitMax, liveSettle = 20*time.Millisecond, 50*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { liveWaitMin, liveWaitMax, liveSettle = a, b, c })
	p := &livePlex{fakePlex: newFakePlex("srvA"), say: make(chan string)}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	e, _, _ := testEngine(t, p.fakePlex, &config.Config{})
	e.plex = &plex.Client{BaseURL: srv.URL, Token: "secret-token", HTTP: srv.Client()}
	return e, p
}

var (
	liveSeason = map[string]any{"ratingKey": "502", "type": "season", "title": "Season 1", "index": 1, "parentTitle": "Quiz Night", "parentRatingKey": "500", "guid": "plex://season/n", "librarySectionID": 2, "librarySectionTitle": "TV"}
	liveShow   = map[string]any{"ratingKey": "500", "type": "show", "title": "Quiz Night", "guid": "plex://show/q", "librarySectionID": 2, "librarySectionTitle": "TV", "Guid": []any{map[string]any{"id": "tvdb://44"}}}
	liveEp     = map[string]any{"ratingKey": "501", "type": "episode", "title": "The New One", "index": 3, "parentIndex": 1, "guid": "plex://episode/n", "grandparentTitle": "Quiz Night",
		"grandparentRatingKey": "500", "parentRatingKey": "502", "librarySectionID": 2, "librarySectionTitle": "TV", "originallyAvailableAt": "2026-12-24", "Guid": []any{map[string]any{"id": "tvdb://45"}}}
)

func TestPlexChangesArriveLive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e, p := liveEngine(t)
	done := make(chan struct{})
	go func() { e.RunPlexLive(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	// Added: known with its show, without a refresh.
	p.put(liveShow)
	p.put(liveEp)
	p.put(liveSeason)
	p.say <- timeline("501", "0") // still working on it
	p.say <- timeline("501", "5")
	until(t, "the new episode", func() bool { eps, _ := e.st.PlexEpisodes(ctx, "Quiz Night"); return len(eps) == 1 })
	until(t, "its show", func() bool { s, _ := e.st.PlexShows(ctx, "Quiz Night"); return len(s) == 1 })

	until(t, "its season", func() bool { x, _ := e.st.GetItemByKey(ctx, "srvA", "502"); return x != nil && x.DeletedAt == 0 })

	// Changed.
	ch := map[string]any{}
	for k, v := range liveEp {
		ch[k] = v
	}
	ch["title"] = "A Better Title"
	p.put(ch)
	p.say <- timeline("501", "5")
	until(t, "the new title", func() bool {
		eps, _ := e.st.PlexEpisodes(ctx, "Quiz Night")
		return len(eps) == 1 && eps[0].Title == "A Better Title"
	})

	// The connection drops, and Plex refuses for a while: no harm, and it is back by itself.
	p.refuse.Store(true)
	p.say <- ""
	n := p.dials.Load()
	until(t, "more tries", func() bool { return p.dials.Load() > n+2 })
	if eps, err := e.st.PlexEpisodes(ctx, "Quiz Night"); err != nil || len(eps) != 1 {
		t.Fatal("the copy should be as it was", eps, err)
	}
	p.refuse.Store(false)

	// Removed: the show goes with everything under it.
	p.remove("500")
	p.remove("501")
	p.say <- timeline("500", "9")
	until(t, "the removed show and its episode", func() bool {
		eps, _ := e.st.PlexEpisodes(ctx, "Quiz Night")
		s, _ := e.st.PlexShows(ctx, "Quiz Night")
		return len(eps) == 0 && len(s) == 0
	})
	if x, _ := e.st.GetItemByKey(ctx, "srvA", "502"); x == nil || x.DeletedAt == 0 {
		t.Fatal("its season should be gone too")
	}
	if b := p.bad.Load(); b != nil {
		t.Fatal(b)
	}
}

// A wrong or broken server saying "not found" must not empty the copy.
func TestAnotherServerRemovesNothing(t *testing.T) {
	ctx := context.Background()
	e, p := liveEngine(t)
	p.put(liveShow)
	p.put(liveEp)
	if err := e.copyFromPlex(ctx, []string{"501"}); err != nil {
		t.Fatal(err)
	}
	p.remove("500")
	p.remove("501")
	p.mu.Lock()
	p.machine = "another"
	p.mu.Unlock()
	if err := e.copyFromPlex(ctx, []string{"500", "501"}); err == nil {
		t.Fatal("it should say it couldn't tell")
	}
	if eps, _ := e.st.PlexEpisodes(ctx, "Quiz Night"); len(eps) != 1 {
		t.Fatal("removed on another server's word")
	}
}

// With the live connection away, a page asks Plex before saying a title isn't
// there, and asks again only after a while.
func TestPagesLookBeforeSayingMissing(t *testing.T) {
	ctx := context.Background()
	e, p := liveEngine(t)
	p.put(liveShow)
	p.put(liveEp)
	info := e.EpisodeInfo(ctx, model.Media{Kind: model.Episode, ShowTitle: "Quiz Night", Season: 1, Episode: 3})
	if info.Plex.Key != "501" {
		t.Fatalf("the episode's page: %+v", info.Plex)
	}
	eps, err := e.ShowEpisodes(ctx, "Quiz Night", "")
	if err != nil || len(eps) != 1 || !eps[0].InPlex {
		t.Fatalf("the show's page: %+v %v", eps, err)
	}
	if e.lookInPlex(ctx, "show", "Never Heard Of It") || e.lookInPlex(ctx, "show", "Never Heard Of It") {
		t.Fatal("nothing to find")
	}
}

func TestArrSyncFindsWhatChanged(t *testing.T) {
	ctx := context.Background()
	list := `[{"id":1,"title":"Stays","tvdbId":1},{"id":2,"title":"Goes","tvdbId":2}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, list) }))
	defer srv.Close()
	e, st, _ := testEngine(t, newFakePlex("m"), &config.Config{})
	in := config.ArrInstance{Kind: "sonarr", Name: "sonarr", URL: srv.URL, APIKey: "k"}
	titles := func() string {
		if err := e.syncArr(ctx, in); err != nil {
			t.Fatal(err)
		}
		h, err := st.ArrHashes(ctx, "sonarr")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(func() (ids []int64) {
			for i := int64(1); i < 9; i++ {
				if h[i] != "" {
					ids = append(ids, i)
				}
			}
			return
		}())
		return string(b)
	}
	if got := titles(); got != "[1,2]" {
		t.Fatal(got)
	}
	list = `[{"id":1,"title":"Stays","tvdbId":1},{"id":3,"title":"New","tvdbId":3}]`
	if got := titles(); got != "[1,3]" {
		t.Fatal(got)
	}
	list = `[]`
	if got := titles(); got != "[1,3]" {
		t.Fatal("an empty answer should change nothing", got)
	}
}

// Auto-delete knows a file that arrived a minute ago, with no live connection
// and before any refresh.
func TestAutoDeleteKnowsANewFile(t *testing.T) {
	ctx := context.Background()
	e, p := liveEngine(t)
	seen := map[string]any{"viewCount": 1}
	for k, v := range liveEp {
		seen[k] = v
	}
	p.put(liveShow)
	p.put(seen)
	m := model.Media{Kind: model.Episode, ShowTitle: "Quiz Night", Title: "The New One", Season: 1, Episode: 3, PlexGUID: "plex://episode/n", ShowIDs: model.IDs{TVDB: 44}}
	if err := e.st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	r := store.DeleteRule{Kind: "series", Title: "Quiz Night", TVDB: 44, Users: []string{"alice"}}
	ok, skipped := e.plexConfirms(ctx, r, []DeleteCandidate{{Title: "Quiz Night", Item: "S01E03", eps: [][2]int{{1, 3}}}})
	if len(ok) != 1 || len(skipped) != 0 {
		t.Fatalf("ok %+v, held back %+v", ok, skipped)
	}
}

// A scan that removed a file without Plex naming it is noticed by the count.
func TestScanCountsTheLibrary(t *testing.T) {
	ctx := context.Background()
	e, p := liveEngine(t)
	p.put(liveShow)
	p.put(liveEp)
	if err := e.copyFromPlex(ctx, []string{"501"}); err != nil {
		t.Fatal(err)
	}
	p.remove("501")
	time.Sleep(1100 * time.Millisecond) // "seen" is kept in whole seconds
	e.recount(ctx, map[string]bool{"2": true}, false)
	until(t, "the removed episode", func() bool { eps, _ := e.st.PlexEpisodes(ctx, "Quiz Night"); return len(eps) == 0 })
	if s, _ := e.st.PlexShows(ctx, "Quiz Night"); len(s) != 1 {
		t.Fatal("the show is still there")
	}
}
