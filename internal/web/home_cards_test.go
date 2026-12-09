package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

var newCards = []string{"pick", "week", "foryou", "ratings", "month", "onthisday", "dropped", "added"}

// oldLayout is a Home saved before the optional cards existed.
const oldLayout = `[{"id":"recent","hidden":false,"wide":true},{"id":"now","hidden":false,"wide":true},{"id":"next","hidden":true,"wide":true},
{"id":"stats","hidden":false,"wide":true},{"id":"activity","hidden":false,"wide":true},{"id":"years","hidden":false,"wide":false},
{"id":"shows","hidden":false,"wide":false},{"id":"movies","hidden":false,"wide":false},{"id":"rewatched","hidden":false,"wide":false},
{"id":"artists","hidden":false,"wide":false},{"id":"shelf","hidden":false,"wide":true},{"id":"shelfrecent","hidden":false,"wide":true}]`

func newCardServer(t *testing.T, cfg *config.Config) (*Server, http.Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if cfg.AdminUser == "" {
		cfg.AdminUser = "admin"
	}
	cfg.WebhookToken, cfg.SessionTTL, cfg.WatchedPercent = "hook", 24*time.Hour, 80
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	s := New(cfg, st, eng, log)
	return s, s.Handler(), st
}

// homeItem finds a card's opening tag on the page.
func homeItem(body, id string) string {
	return regexp.MustCompile(`<div class="home-item[^"]*" data-id="` + id + `"[^>]*>`).FindString(body)
}

func shownIDs(layout []HomeSection) []string {
	var out []string
	for _, h := range layout {
		if !h.Hidden {
			out = append(out, h.ID)
		}
	}
	return out
}

func TestHomeNewCardsHiddenForOldLayout(t *testing.T) {
	var saved []HomeSection
	if err := json.Unmarshal([]byte(oldLayout), &saved); err != nil {
		t.Fatal(err)
	}
	got := mergeHomeLayout(saved, homeDefaults())
	if got[0].ID != "recent" || got[1].ID != "now" || !got[2].Hidden {
		t.Fatalf("the saved order and choices should stay: %+v", got[:3])
	}
	for _, id := range newCards {
		found := false
		for _, h := range got {
			if h.ID == id {
				found = true
				if !h.Hidden || h.Title == "" || h.Desc == "" {
					t.Errorf("%s should be in the gallery, hidden, with a name and description: %+v", id, h)
				}
			}
		}
		if !found {
			t.Errorf("%s missing from the layout", id)
		}
	}
	// On the page too: the cards are there for the gallery, but hidden, and
	// none of them was worked out.
	s, h, st := newCardServer(t, &config.Config{})
	if err := st.SetKV(t.Context(), homeLayoutKey, oldLayout); err != nil {
		t.Fatal(err)
	}
	body := newClient(t, h, "10.0.9.1").get("/").Body.String()
	for _, id := range newCards {
		if tag := homeItem(body, id); !strings.Contains(tag, `data-hidden="1"`) || !strings.Contains(tag, "data-desc=") {
			t.Errorf("%s should be hidden on an old Home: %q", id, tag)
		}
		cardCache.Lock()
		for k := range cardCache.m {
			if strings.HasPrefix(k, s.cardKey(id, "")) {
				t.Errorf("hidden card %s was worked out", id)
			}
		}
		cardCache.Unlock()
	}
	if !strings.Contains(body, `id="home-add"`) || !strings.Contains(body, `id="home-gallery"`) {
		t.Error("Home should have an Add a card button and gallery")
	}
}

func TestHomeAddAndRemoveCards(t *testing.T) {
	_, h, _ := newCardServer(t, &config.Config{})
	c := newClient(t, h, "10.0.9.2")
	layout := homeDefaults()
	for i := range layout {
		switch layout[i].ID {
		case "month":
			layout[i].Hidden = false // added
		case "recent":
			layout[i].Hidden = true // removed
		}
	}
	b, _ := json.Marshal(layout)
	if w := c.form("/home/layout", url.Values{"layout": {string(b)}}); w.Code != http.StatusNoContent {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	body := waitCards(t, c, "/")
	if tag := homeItem(body, "month"); tag == "" || strings.Contains(tag, "data-hidden") {
		t.Errorf("added card should show: %q", tag)
	}
	if !strings.Contains(body, `id="card-month"`) || !strings.Contains(body, "so far") {
		t.Error("the added card should be filled in")
	}
	if tag := homeItem(body, "recent"); !strings.Contains(tag, `data-hidden="1"`) {
		t.Errorf("removed card should be hidden: %q", tag)
	}
	// Removing it again takes it off.
	for i := range layout {
		if layout[i].ID == "month" {
			layout[i].Hidden = true
		}
	}
	b, _ = json.Marshal(layout)
	c.form("/home/layout", url.Values{"layout": {string(b)}})
	if tag := homeItem(c.get("/").Body.String(), "month"); !strings.Contains(tag, `data-hidden="1"`) {
		t.Errorf("card should be removed: %q", tag)
	}
}

func TestHomeLayoutPerPerson(t *testing.T) {
	s, _, st := newCardServer(t, &config.Config{})
	ctx := t.Context()
	site := homeDefaults()
	for i := range site {
		if site[i].ID == "pick" {
			site[i].Hidden = false
		}
	}
	b, _ := json.Marshal(site)
	st.SetKV(ctx, homeLayoutKey, string(b))
	own := homeDefaults()
	for i := range own {
		if own[i].ID == "ratings" {
			own[i].Hidden = false
		}
	}
	b, _ = json.Marshal(own)
	st.SetKV(ctx, homeUserKey("bob"), string(b))
	has := func(l []HomeSection, id string) bool {
		return strings.Contains(","+strings.Join(shownIDs(l), ",")+",", ","+id+",")
	}
	if l := s.homeLayout(ctx, "bob"); !has(l, "ratings") || has(l, "pick") {
		t.Errorf("bob should get his own Home: %v", shownIDs(l))
	}
	if l := s.homeLayout(ctx, "ann"); !has(l, "pick") || has(l, "ratings") {
		t.Errorf("ann has none of her own and should get the site's: %v", shownIDs(l))
	}
	if l := s.homeLayout(ctx, ""); !has(l, "pick") {
		t.Errorf("site layout: %v", shownIDs(l))
	}

	// Through the pages: with sign-in on, saving keeps it to the person.
	h, st2 := newTestServer(t, "s3cret")
	st2.SetKV(ctx, homeLayoutKey, string(func() []byte { b, _ := json.Marshal(site); return b }()))
	c := newClient(t, h, "10.0.9.3")
	c.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}})
	if tag := homeItem(c.get("/").Body.String(), "pick"); tag == "" || strings.Contains(tag, "data-hidden") {
		t.Fatalf("before saving, the site's layout: %q", tag)
	}
	mine := homeDefaults() // pick stays hidden for admin
	b, _ = json.Marshal(mine)
	if w := c.form("/home/layout", url.Values{"layout": {string(b)}}); w.Code != http.StatusNoContent {
		t.Fatalf("save: %d", w.Code)
	}
	if raw, _ := st2.GetKV(ctx, homeUserKey("admin")); !strings.Contains(raw, `"pick"`) {
		t.Fatalf("not saved to the sign-in: %q", raw)
	}
	if raw, _ := st2.GetKV(ctx, homeLayoutKey); !strings.Contains(raw, `{"id":"pick","hidden":false`) {
		t.Fatalf("site layout changed: %q", raw)
	}
	body := c.get("/").Body.String()
	if tag := homeItem(body, "pick"); !strings.Contains(tag, `data-hidden="1"`) {
		t.Errorf("admin's own layout should apply: %q", tag)
	}
	if !strings.Contains(body, "This is your own Home") {
		t.Error("the editor should say the Home is the person's own")
	}
	// Reset goes back to the site's.
	c.form("/home/layout/reset", nil)
	if tag := homeItem(c.get("/").Body.String(), "pick"); tag == "" || strings.Contains(tag, "data-hidden") {
		t.Errorf("after reset, the site's layout: %q", tag)
	}
}

// waitCards loads a page until no card is still being worked out.
func waitCards(t *testing.T, c *client, path string) string {
	t.Helper()
	var body string
	for range 100 {
		body = c.get(path).Body.String()
		if !strings.Contains(body, "Working it out") {
			return body
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("cards never finished:\n%s", body)
	return body
}

func allCardsLayout(t *testing.T, st *store.Store) {
	t.Helper()
	l := homeDefaults()
	for i := range l {
		l[i].Hidden = false
	}
	b, _ := json.Marshal(l)
	if err := st.SetKV(t.Context(), homeLayoutKey, string(b)); err != nil {
		t.Fatal(err)
	}
}

func TestHomeCardsEmpty(t *testing.T) {
	_, h, st := newCardServer(t, &config.Config{})
	allCardsLayout(t, st)
	body := waitCards(t, newClient(t, h, "10.0.9.4"), "/")
	for _, want := range []string{
		"Nothing unwatched on the watchlist", "Connect Sonarr or Radarr", "No recommendations yet", "Nothing rated yet",
		`id="card-month"`, "had 0 plays in all", "Nothing was watched on", "No dropped shows", "Nothing yet. New titles show here",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("empty Home lacks %q", want)
		}
	}
	if strings.Contains(body, "Couldn't work this out") {
		t.Error("a card failed on an empty library")
	}
}

func TestHomeCardsWithData(t *testing.T) {
	now := time.Now()
	sonarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		at := now.Add(24 * time.Hour).UTC().Format(time.RFC3339)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `[{"seasonNumber":2,"episodeNumber":3,"title":"The Return","airDateUtc":"`+at+`","series":{"title":"Best Medicine"}},
			{"seasonNumber":1,"episodeNumber":1,"title":"Pilot","airDateUtc":"`+at+`","series":{"title":"Not Mine At All"}}]`)
	}))
	t.Cleanup(sonarr.Close)
	cfg := &config.Config{PrivateLibraries: []string{"Private"},
		Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: sonarr.URL, APIKey: "sonarr-secret-key"}}}
	_, h, st := newCardServer(t, cfg)
	ctx := t.Context()
	ep := model.Media{Kind: model.Episode, Title: "Pilot", ShowTitle: "Best Medicine", Season: 1, Episode: 1, DurationS: 1800}
	old := model.Media{Kind: model.Movie, Title: "Old Favourite", Year: 1990, DurationS: 6000}
	for _, m := range []*model.Media{&ep, &old} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	st.RecordPlay(ctx, ep.ID, "sam", now.Add(-time.Minute), "test", "", false)
	st.RecordPlay(ctx, old.ID, "sam", now.AddDate(-3, 0, 0), "test", "", false)
	if err := st.SetRating(ctx, old.ID, "sam", 9, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddWatchItem(ctx, store.WatchItem{Kind: "movie", Title: "Arrival", Year: 2016, Source: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := st.DropShow(ctx, "sam", "Gave Up Show"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveRecRun(ctx, &store.RecRun{User: "sam", Provider: "test", Recs: []store.Rec{{Kind: "movie", Title: "Recommended Film", Year: 2020}}}); err != nil {
		t.Fatal(err)
	}
	for i, it := range []store.PlexItem{
		{Type: "movie", Title: "Brand New Movie", Year: 2026, SectionTitle: "Movies"},
		{Type: "episode", Title: "Ep", GrandparentTitle: "Fresh Show", SectionTitle: "TV"},
		{Type: "episode", Title: "Ep 2", GrandparentTitle: "Fresh Show", SectionTitle: "TV"},
		{Type: "movie", Title: "Hidden Away", SectionTitle: "Private"},
	} {
		it.ServerID, it.RatingKey, it.AddedAt = "srv", string(rune('a'+i)), now.Add(-time.Hour).Unix()
		if _, err := st.SaveItem(ctx, &it); err != nil {
			t.Fatal(err)
		}
	}
	allCardsLayout(t, st)
	c := newClient(t, h, "10.0.9.5")
	body := waitCards(t, c, "/")
	for _, want := range []string{
		"Arrival", "1 unwatched on the watchlist", // pick
		"Best Medicine", "S02E03", // week
		"Recommended Film",                                              // for you
		"★ 9.0",                                                         // ratings
		"by now in",                                                     // month
		"3 years ago",                                                   // on this day
		"Gave Up Show", "See and undrop", "/watchlist?user=sam#dropped", // dropped
		"Brand New Movie", "Fresh Show", "2 new episodes", // additions
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
	for _, not := range []string{"Not Mine At All", "Hidden Away", "Couldn't work this out"} {
		if strings.Contains(body, not) {
			t.Errorf("Home shouldn't show %q", not)
		}
	}

	// The apps get the same cards as JSON, and nothing secret.
	w := c.do("GET", "/", nil, map[string]string{"Accept": "application/json"})
	var out struct {
		Page  string                     `json:"page"`
		Cards map[string]json.RawMessage `json:"Cards"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Page != "dashboard" {
		t.Fatalf("page JSON: %v %.300s", err, w.Body)
	}
	for _, id := range newCards {
		if len(out.Cards[id]) == 0 {
			t.Errorf("JSON lacks the %s card", id)
		}
	}
	for _, secret := range []string{"secret", "APIKey", "hook", "Token", `"Arr":`} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("page JSON leaks %q", secret)
		}
	}
}

// Warm builds Home at startup; it must leave the optional cards alone.
func TestWarmSkipsCards(t *testing.T) {
	s, _, st := newCardServer(t, &config.Config{})
	allCardsLayout(t, st)
	cards, pending := s.homeCards(withoutCards(t.Context()), s.homeLayout(t.Context(), ""), "", "", newSteps())
	if len(cards) != 0 || len(pending) != 0 {
		t.Fatalf("startup worked out cards: %v %v", cards, pending)
	}
}
