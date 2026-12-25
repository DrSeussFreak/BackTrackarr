package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// countingSink is a sync service that is always ready; what would be sent
// to it waits in the queue, where the test counts it.
type countingSink struct{}

func (countingSink) Name() string                                     { return "trakt" }
func (countingSink) Label() string                                    { return "Trakt" }
func (countingSink) Kind() string                                     { return "trakt" }
func (countingSink) Configured() bool                                 { return true }
func (countingSink) Ready(context.Context) bool                       { return true }
func (countingSink) Send(context.Context, model.Event) error          { return nil }
func (countingSink) SendHistory(context.Context, []model.Event) error { return nil }

// Explore lists come through BackTrackarr with the watchlist marked, a
// title can be put on the watchlist and taken off, scores are gathered, and
// a request goes to Seerr with the TMDB id.
func TestExploreThroughBackTrackarr(t *testing.T) {
	var seerrBody string
	out := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /3/trending/movie/week":
			io.WriteString(w, `{"results":[{"id":603,"title":"The Matrix","release_date":"1999-03-31","overview":"A hacker.","poster_path":"/m.jpg","vote_average":8.23,"vote_count":26000},
				{"id":9,"title":"Grown-ups only","adult":true}]}`)
		case "GET /3/movie/603":
			io.WriteString(w, `{"imdb_id":"tt0133093","title":"The Matrix","release_date":"1999-03-31","vote_average":8.23,"vote_count":26000}`)
		case "POST /": // AniList
			io.WriteString(w, `{"data":{"Page":{"media":[{"id":21,"idMal":21,"averageScore":88,"popularity":500000,"siteUrl":"https://anilist.co/anime/21",
				"title":{"romaji":"ONE PIECE","english":"One Piece"},"startDate":{"year":1999},"coverImage":{"large":"https://img.example/op.jpg"},"description":"Pirates.<br><i>Lots</i> of them."}]}}}`)
		case "GET /v2/anime/ranking":
			if r.Header.Get("X-MAL-CLIENT-ID") != "malid" || r.URL.Query().Get("ranking_type") != "airing" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"data":[{"node":{"id":52991,"title":"Sousou no Frieren","alternative_titles":{"en":"Frieren"},"mean":9.3,"num_scoring_users":700000,
				"start_date":"2023-09-29","media_type":"tv","main_picture":{"large":"https://img.example/f.jpg"}}}]}`)
		case "GET /api/v1/search":
			io.WriteString(w, `{"results":[{"id":1,"mediaType":"tv","name":"Frieren the Other","firstAirDate":"2023-01-01"},
				{"id":2,"mediaType":"tv","name":"Frieren","firstAirDate":"1990-01-01"},{"id":209867,"mediaType":"tv","name":"Frieren!","firstAirDate":"2023-09-29"}]}`)
		case "POST /api/v1/request":
			b, _ := io.ReadAll(r.Body)
			seerrBody = string(b)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer out.Close()

	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80, TMDBKey: "k", TMDBURL: out.URL, TMDBImageURL: "https://image.example",
		AniListURL: out.URL, MALClientID: "malid", MALURL: out.URL, SeerrURL: out.URL, SeerrKey: "sk"}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	js := map[string]string{"Content-Type": "application/json"}

	var src struct {
		Sources []core.ExploreSource
		Seerr   bool
		Can     map[string]bool
	}
	w := c.do("GET", "/api/explore/sources", nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &src) != nil || !src.Seerr || !src.Can["watchlist"] {
		t.Fatalf("sources: %d %s", w.Code, w.Body)
	}
	ready := map[string]bool{}
	for _, s := range src.Sources {
		ready[s.ID] = s.Ready
	}
	if !ready["tmdb"] || !ready["anilist"] || !ready["myanimelist"] || ready["trakt"] || ready["simkl"] || ready["plex"] {
		t.Fatalf("which services are ready: %v", ready)
	}

	type item struct {
		sinks.ExploreItem
		OnWatchlist bool `json:"on_watchlist"`
	}
	list := func(q string) []item {
		t.Helper()
		var got struct{ Items []item }
		w := c.do("GET", "/api/explore?"+q, nil, nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("explore %s: %d %s", q, w.Code, w.Body)
		}
		return got.Items
	}
	got := list("source=tmdb&list=trending&kind=movie")
	if len(got) != 1 || got[0].Title != "The Matrix" || got[0].Year != 1999 || got[0].TMDB != 603 || got[0].Score != 8.2 ||
		got[0].Poster != "https://image.example/t/p/w342/m.jpg" || got[0].OnWatchlist {
		t.Fatalf("tmdb trending: %+v", got)
	}
	if a := list("source=anilist&list=trending&kind=show"); len(a) != 1 || a[0].Title != "One Piece" || a[0].AniList != 21 || a[0].Score != 8.8 ||
		a[0].Overview != "Pirates.\nLots of them." {
		t.Fatalf("anilist: %+v", a)
	}
	if m := list("source=myanimelist&list=airing&kind=show"); len(m) != 1 || m[0].Title != "Frieren" || m[0].MAL != 52991 || m[0].Year != 2023 || m[0].Score != 9.3 {
		t.Fatalf("myanimelist: %+v", m)
	}
	// A service without its key says what is missing; an unknown list is 404.
	if w := c.do("GET", "/api/explore?source=trakt&list=trending&kind=movie", nil, nil); w.Code != 409 || !strings.Contains(w.Body.String(), "Add Trakt") {
		t.Fatalf("trakt without a key: %d %s", w.Code, w.Body)
	}
	if w := c.do("GET", "/api/explore?source=tmdb&list=nope&kind=movie", nil, nil); w.Code != 404 {
		t.Fatalf("unknown list: %d %s", w.Code, w.Body)
	}

	// The watchlist: on, marked, off again.
	body := `{"op":"add","kind":"movie","title":"The Matrix","year":1999,"tmdb":603}`
	if w := c.do("POST", "/api/explore/watchlist", strings.NewReader(body), js); w.Code != 200 || !strings.Contains(w.Body.String(), `"changed":true`) {
		t.Fatalf("add to watchlist: %d %s", w.Code, w.Body)
	}
	if got := list("source=tmdb&list=trending&kind=movie"); !got[0].OnWatchlist {
		t.Fatal("the title should show as on the watchlist")
	}
	if wl, _ := st.WatchItemsPlain(context.Background(), 0); len(wl) != 1 || wl[0].TMDB != 603 {
		t.Fatalf("watchlist: %+v", wl)
	}
	body = strings.Replace(body, "add", "remove", 1)
	if w := c.do("POST", "/api/explore/watchlist", strings.NewReader(body), js); w.Code != 200 {
		t.Fatalf("remove from watchlist: %d %s", w.Code, w.Body)
	}
	if got := list("source=tmdb&list=trending&kind=movie"); got[0].OnWatchlist {
		t.Fatal("the title should be off the watchlist again")
	}

	// Scores.
	w = c.do("GET", "/api/explore/scores?kind=movie&tmdb=603", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"label":"TMDB","value":"8.2"`) {
		t.Fatalf("scores: %d %s", w.Code, w.Body)
	}

	// A request in Seerr.
	w = c.do("POST", "/api/explore/request", strings.NewReader(`{"kind":"movie","title":"The Matrix","tmdb":603}`), js)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Requested") || !strings.Contains(seerrBody, `"mediaId":603`) || !strings.Contains(seerrBody, `"mediaType":"movie"`) {
		t.Fatalf("request: %d %s (Seerr got %s)", w.Code, w.Body, seerrBody)
	}
	// An anime has no TMDB id: found in Seerr by its exact name and year.
	w = c.do("POST", "/api/explore/request", strings.NewReader(`{"kind":"show","title":"Frieren","year":2023}`), js)
	if w.Code != 200 || !strings.Contains(seerrBody, `"mediaId":209867`) {
		t.Fatalf("request by name: %d %s (Seerr got %s)", w.Code, w.Body, seerrBody)
	}
	if w := c.do("POST", "/api/explore/request", strings.NewReader(`{"kind":"movie","title":"No id"}`), js); w.Code != 400 {
		t.Fatalf("a request without an id: %d %s", w.Code, w.Body)
	}
}

// A play finished in Frontarr is taken once: when Plex reported it first,
// or reports it afterwards, nothing is recorded or sent a second time. A
// name nobody has plays under is refused, a play from a private library is
// kept but never sent, and half a film isn't a play.
func TestFrontarrWatchedOnce(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80, PrivateLibraries: []string{"Private"}}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, []sinks.Sink{countingSink{}}, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	ctx := context.Background()
	js := map[string]string{"Content-Type": "application/json"}

	queued := func() int64 {
		t.Helper()
		stats, err := st.OutboxStats(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if s := stats["trakt"]; s != nil {
			return s.Pending + s.Sent
		}
		return 0
	}
	plays := func() int {
		t.Helper()
		rows, err := st.History(ctx, store.HistoryQuery{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	fromPlex := func(m model.Media) {
		t.Helper()
		if err := eng.Ingest(ctx, model.Event{Action: model.ActWatched, Media: m, User: "sam", Owner: true, Player: "Living room",
			At: time.Now(), Source: "plex-webhook", Progress: 95}, true); err != nil {
			t.Fatal(err)
		}
	}
	watched := func(body string) (int, string) {
		t.Helper()
		w := c.do("POST", "/api/frontarr/watched", strings.NewReader(body), js)
		var got struct{ Result string }
		json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, got.Result
	}

	matrix := model.Media{Kind: model.Movie, Title: "The Matrix", Year: 1999, IDs: model.IDs{IMDB: "tt0133093", TMDB: 603}, PlexGUID: "plex://movie/a1"}
	fromPlex(matrix)
	if plays() != 1 || queued() != 1 {
		t.Fatalf("after Plex's report: %d plays, %d queued", plays(), queued())
	}

	// Plex told first, then Frontarr: nothing new.
	if code, res := watched(`{"person":"owner","progress":96,"player":"Frontarr · Mac","kind":"movie","title":"The Matrix","year":1999,
		"ids":{"imdb":"tt0133093","tmdb":603},"plex_guid":"plex://movie/a1"}`); code != 200 || res != core.FrontarrKnown {
		t.Fatalf("a play Plex already reported: %d %q", code, res)
	}
	if plays() != 1 || queued() != 1 {
		t.Fatalf("a play was doubled: %d plays, %d queued", plays(), queued())
	}

	// Frontarr tells first, then Plex: recorded and queued once.
	ep := `{"person":"owner","progress":92,"player":"Frontarr · Android","kind":"episode","title":"Human Flesh","show_title":"Bob's Burgers","season":1,"episode":1,
		"show_ids":{"tvdb":194031},"plex_guid":"plex://episode/b2"}`
	if code, res := watched(ep); code != 200 || res != core.FrontarrRecorded {
		t.Fatalf("a new play: %d %q", code, res)
	}
	if plays() != 2 || queued() != 2 {
		t.Fatalf("after Frontarr's report: %d plays, %d queued", plays(), queued())
	}
	fromPlex(model.Media{Kind: model.Episode, Title: "Human Flesh", ShowTitle: "Bob's Burgers", Season: 1, Episode: 1,
		ShowIDs: model.IDs{TVDB: 194031}, PlexGUID: "plex://episode/b2"})
	if code, res := watched(ep); code != 200 || res != core.FrontarrKnown {
		t.Fatalf("the same play again: %d %q", code, res)
	}
	if plays() != 2 || queued() != 2 {
		t.Fatalf("a play was doubled: %d plays, %d queued", plays(), queued())
	}
	if rows, _ := st.History(ctx, store.HistoryQuery{Limit: 100}); rows[0].Source != core.FrontarrSource && rows[1].Source != core.FrontarrSource {
		t.Fatalf("the play should say it came from Frontarr: %+v", rows)
	}

	// Paused in the evening, finished the next morning: still one play.
	early := model.Media{Kind: model.Movie, Title: "Alien", Year: 1979, IDs: model.IDs{TMDB: 348}}
	if err := eng.Ingest(ctx, model.Event{Action: model.ActWatched, Media: early, User: "sam", Owner: true, At: time.Now().Add(-10 * time.Hour), Source: "plex-webhook", Progress: 90}, true); err != nil {
		t.Fatal(err)
	}
	if code, res := watched(`{"person":"owner","progress":97,"kind":"movie","title":"Alien","year":1979,"ids":{"tmdb":348}}`); code != 200 || res != core.FrontarrKnown || plays() != 3 || queued() != 3 {
		t.Fatalf("finished the next morning: %d %q, %d plays, %d queued", code, res, plays(), queued())
	}

	// A name with no plays here: left to Plex.
	if code, _ := watched(`{"person":"stranger","progress":99,"kind":"movie","title":"Heat","year":1995,"ids":{"imdb":"tt0113277"}}`); code != 409 {
		t.Fatalf("an unknown person: %d", code)
	}
	// Half a film.
	if code, res := watched(`{"person":"owner","progress":50,"kind":"movie","title":"Heat","year":1995,"ids":{"imdb":"tt0113277"}}`); code != 200 || res != core.FrontarrEarly {
		t.Fatalf("half a film: %d %q", code, res)
	}
	// No id to match on.
	if code, _ := watched(`{"person":"owner","progress":99,"kind":"movie","title":"Home video"}`); code != 400 {
		t.Fatalf("a title without ids: %d", code)
	}
	if plays() != 3 || queued() != 3 {
		t.Fatalf("refused plays were kept: %d plays, %d queued", plays(), queued())
	}
	// A private library: kept here, never sent.
	w := c.do("POST", "/api/frontarr/watched", strings.NewReader(`{"person":"owner","progress":99,"section_title":"Private","kind":"movie","title":"Heat","year":1995,
		"ids":{"imdb":"tt0113277"}}`), js)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"result":"recorded"`) || !strings.Contains(w.Body.String(), `"sent_on":false`) {
		t.Fatalf("a private play: %d %s", w.Code, w.Body)
	}
	if queued() != 3 {
		t.Fatalf("a private play was queued for Trakt: %d", queued())
	}

	// Where the watches go.
	var status struct {
		Services []syncService
		Person   string
		MineSent bool `json:"mine_sent"`
		Manage   bool
	}
	w = c.do("GET", "/api/sync/status", nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	if len(status.Services) != 1 || status.Services[0].Label != "Trakt" || !status.Services[0].Connected || status.Services[0].Waiting != 3 ||
		status.Person != "sam" || !status.MineSent || !status.Manage {
		t.Fatalf("status: %+v", status)
	}
	if w := c.do("POST", "/api/sync/trakt/retry", nil, js); w.Code != 200 {
		t.Fatalf("retry: %d %s", w.Code, w.Body)
	}
	if w := c.do("POST", "/api/sync/nothing/retry", nil, js); w.Code != 404 {
		t.Fatalf("retry of an unknown service: %d", w.Code)
	}

	// Two people and no Plex to say who the owner is: nothing is guessed.
	if err := eng.Ingest(ctx, model.Event{Action: model.ActWatched, Media: matrix, User: "kim", At: time.Now(), Source: "plex-webhook", Progress: 95}, true); err != nil {
		t.Fatal(err)
	}
	if code, _ := watched(`{"person":"owner","progress":99,"kind":"movie","title":"Up","year":2009,"ids":{"tmdb":14160}}`); code != 409 {
		t.Fatalf("an owner nobody can name: %d", code)
	}
}
