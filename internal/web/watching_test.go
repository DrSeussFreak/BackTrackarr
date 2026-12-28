package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func formJSON(c *client, path string, v url.Values) (int, map[string]any) {
	w := c.do("POST", path, strings.NewReader(v.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestRatingAndWatchlistFromTitlePage(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.1.1")
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	ep := model.Media{Kind: model.Episode, ShowTitle: "Andor", Season: 1, Episode: 1, Title: "Kassa"}
	st.UpsertMedia(ctx, &heat)
	st.UpsertMedia(ctx, &ep)
	st.RecordPlay(ctx, ep.ID, "sam", time.Unix(1700000000, 0), "plex", "", false)
	path := fmt.Sprintf("/title/%d", heat.ID)

	page := c.get(path).Body.String()
	for _, want := range []string{`action="/title/` + fmt.Sprint(heat.ID) + `/rate"`, `aria-label="Rate 10 of 10"`, "Tap a star to rate", "☆ Want to watch", "m watching this now"} {
		if !strings.Contains(page, want) {
			t.Errorf("title page should have %q", want)
		}
	}

	// Rating without script: a form post, back to the page with a message.
	w := c.form(path+"/rate", url.Values{"rating": {"8"}, "user": {"sam"}, "back": {path}})
	if w.Code != 303 || w.Header().Get("Location") != path {
		t.Fatalf("rate: %d %s", w.Code, w.Header().Get("Location"))
	}
	if st.Rating(ctx, heat.ID, "sam") != 8 {
		t.Fatal("rating not saved")
	}
	// With script: JSON back.
	code, out := formJSON(c, path+"/rate", url.Values{"rating": {"9.5"}, "user": {"sam"}})
	if code != 200 || out["rating"] != 9.5 || !strings.Contains(fmt.Sprint(out["message"]), "Rated 9.5 of 10") {
		t.Fatalf("rate JSON: %d %v", code, out)
	}
	if code, out := formJSON(c, path+"/rate", url.Values{"rating": {"12"}}); code != 400 || out["error"] == nil {
		t.Errorf("a bad rating is refused: %d %v", code, out)
	}
	if page := c.get(path + "?user=sam").Body.String(); strings.Count(page, `class="star on"`) != 9 {
		t.Errorf("9.5 shows nine full stars, got %d", strings.Count(page, `class="star on"`))
	}

	// Want to watch, then it shows as on the watchlist.
	w = c.form("/watchlist/add", url.Values{"kind": {"movie"}, "title": {"Heat"}, "year": {"1995"}, "imdb": {"tt0113277"}, "back": {path}})
	if w.Code != 303 || w.Header().Get("Location") != path {
		t.Fatalf("add: %d", w.Code)
	}
	if page := c.get(path).Body.String(); !strings.Contains(page, "★ On watchlist") {
		t.Error("the title page should say it's on the watchlist")
	}
	// An episode's button adds the show.
	if page := c.get(fmt.Sprintf("/title/%d", ep.ID)).Body.String(); !strings.Contains(page, "☆ Want to watch the show") {
		t.Error("episodes offer the show")
	}
	c.form("/watchlist/add", url.Values{"kind": {"episode"}, "title": {"Andor"}})
	wl := c.get("/watchlist?user=sam").Body.String()
	if !strings.Contains(wl, ">Heat</span>") || !strings.Contains(wl, ">Andor</span>") || strings.Count(wl, "✓ Watched") != 1 {
		t.Errorf("watchlist page:\n%s", wl)
	}
	if !strings.Contains(c.get("/watchlist?show=unwatched").Body.String(), ">Heat</span>") {
		t.Error("Heat is unwatched")
	}

	// Lists: make one, add to it, delete it.
	w = c.form("/lists", url.Values{"name": {"Halloween"}})
	loc := w.Header().Get("Location")
	if !strings.HasPrefix(loc, "/lists/") {
		t.Fatalf("new list should open: %s", loc)
	}
	id := strings.TrimPrefix(loc, "/lists/")
	c.form("/watchlist/add", url.Values{"kind": {"movie"}, "title": {"Scream"}, "list": {id}})
	if page := c.get(loc).Body.String(); !strings.Contains(page, ">Scream</span>") || strings.Contains(page, ">Heat</span>") {
		t.Errorf("list page holds only its own titles:\n%s", page)
	}
	// Add straight to a new list from a title page.
	c.form("/watchlist/add", url.Values{"kind": {"movie"}, "title": {"Heat"}, "newlist": {"Pacino"}})
	if lists, _ := st.WatchLists(ctx); len(lists) != 2 {
		t.Errorf("lists: %+v", lists)
	}
	c.form("/lists/"+id+"/delete", nil)
	if w := c.get(loc); w.Code != 404 {
		t.Errorf("deleted list: %d", w.Code)
	}

	// Remove from the watchlist.
	items, _ := st.WatchItems(ctx, 0, "")
	c.form(fmt.Sprintf("/watchlist/%d/remove", items[0].ID), url.Values{"back": {"/watchlist"}})
	if left, _ := st.WatchItems(ctx, 0, ""); len(left) != 1 {
		t.Errorf("one title should be left, got %d", len(left))
	}
}

func TestCheckinPages(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.1.2")
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, DurationS: 3600}
	st.UpsertMedia(ctx, &m)
	path := fmt.Sprintf("/title/%d", m.ID)
	if w := c.form("/checkin", url.Values{"id": {fmt.Sprint(m.ID)}, "user": {"sam"}, "back": {path}}); w.Code != 303 {
		t.Fatalf("check in: %d", w.Code)
	}
	if page := c.get(path).Body.String(); !strings.Contains(page, "Watching now") || !strings.Contains(page, "✓ Finished") {
		t.Error("the title page shows the check-in")
	}
	dash := c.get("/").Body.String()
	if !strings.Contains(dash, "is watching") || !strings.Contains(dash, "Heat (1995)") {
		t.Errorf("the dashboard shows the check-in:\n%s", dash)
	}
	open, _ := st.OpenCheckins(ctx, "")
	c.form(fmt.Sprintf("/checkin/%d/finish", open[0].ID), url.Values{"back": {path}})
	if !st.HasPlay(ctx, m.ID, "sam") {
		t.Error("finished check-in is a play")
	}
	if page := c.get(path).Body.String(); strings.Contains(page, "Watching now") {
		t.Error("no check-in after finishing")
	}
}

func TestCalendarPageAndFeed(t *testing.T) {
	h, _ := newTestServer(t, "s3cret")
	c := newClient(t, h, "10.0.1.3")
	c.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}})
	page := c.get("/calendar").Body.String()
	if !strings.Contains(page, "Connect Sonarr or Radarr") {
		t.Errorf("no Sonarr or Radarr: say how to fill it:\n%s", page)
	}
	if !strings.Contains(c.get("/calendar?view=week&d=2026-12-09").Body.String(), "Week of Dec 6, 2026") {
		t.Error("week view starts on Sunday")
	}
	w := c.form("/calendar/link", nil)
	feed := regexp.MustCompile(`/ical/[A-Za-z0-9_-]+\.ics`).FindString(w.Body.String())
	if feed == "" {
		t.Fatalf("the new link should be shown once:\n%s", w.Body.String())
	}
	anon := newClient(t, h, "10.0.1.4")
	got := anon.do("GET", feed, nil, nil)
	if got.Code != 200 || !strings.HasPrefix(got.Body.String(), "BEGIN:VCALENDAR\r\n") || got.Header().Get("Content-Type") != "text/calendar; charset=utf-8" {
		t.Fatalf("feed: %d %q", got.Code, got.Body.String())
	}
	if anon.do("GET", "/ical/wrong.ics", nil, nil).Code != 404 {
		t.Error("a wrong link must not work")
	}
	if !strings.Contains(c.get("/calendar").Body.String(), "Make a new link") {
		t.Error("the page says a link is on")
	}
	c.form("/calendar/link/off", nil)
	if anon.do("GET", feed, nil, nil).Code != 404 {
		t.Error("after turning it off the link stops working")
	}
	// The app shell is public; the pages aren't.
	if w := anon.do("GET", "/manifest.webmanifest", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"start_url":"/"`) {
		t.Errorf("manifest: %d %s", w.Code, w.Body.String())
	}
	if w := anon.do("GET", "/sw.js", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `url.pathname.startsWith("/static/")`) {
		t.Errorf("service worker: %d", w.Code)
	}
	if w := anon.do("GET", "/static/offline.html", nil, nil); w.Code != 200 {
		t.Errorf("offline page: %d", w.Code)
	}
	// The logo at its usual addresses, for password managers and bookmarks.
	for path, kind := range map[string]string{"/favicon.ico": "image/x-icon", "/apple-touch-icon.png": "image/png", "/apple-touch-icon-precomposed.png": "image/png", "/icon-192.png": "image/png", "/icon-512.png": "image/png"} {
		if w := anon.do("GET", path, nil, nil); w.Code != 200 || w.Header().Get("Content-Type") != kind || w.Body.Len() < 100 {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
	if w := anon.do("GET", "/robots.txt", nil, nil); w.Code != 200 || w.Body.String() != "User-agent: *\nDisallow: /\n" {
		t.Errorf("robots.txt: %d %q", w.Code, w.Body.String())
	}
	if w := anon.do("GET", "/.well-known/change-password", nil, nil); w.Code != 302 || w.Header().Get("Location") != "/security" {
		t.Errorf("change-password: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := anon.do("GET", "/watchlist", nil, nil); w.Code != 401 {
		t.Errorf("pages still need signing in: %d", w.Code)
	}
}

func TestICSCalendar(t *testing.T) {
	at := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	out := icsCalendar([]core.ComingSoon{
		{Kind: "episode", Title: "Andor, Rogue; One", Detail: "S02E06 · A very long episode title that keeps going and going so the line has to be folded", What: "airs", At: at.Unix(), From: "sonarr", Season: 2, Episode: 6},
		{Kind: "movie", Title: "Dune", Detail: "2026", What: "digital release", At: at.Unix(), From: "radarr", DateOnly: true},
	}, at)
	for _, want := range []string{"SUMMARY:Andor\\, Rogue\\; One S02E06\r\n", "DTSTART:20261210T020000Z\r\n", "DTSTART;VALUE=DATE:20261210\r\n", "DTEND;VALUE=DATE:20261211\r\n", "SUMMARY:Dune (digital release)\r\n", "END:VCALENDAR\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("ics should contain %q:\n%s", want, out)
		}
	}
	for _, l := range strings.Split(out, "\r\n") {
		if len(l) > 75 {
			t.Errorf("line longer than 75 octets: %q", l)
		}
	}
}

func TestYearInReview(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.1.5")
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, DurationS: 10200}
	st.UpsertMedia(ctx, &heat)
	st.RecordPlay(ctx, heat.ID, "sam", time.Date(2025, 2, 1, 20, 0, 0, 0, time.Local), "plex", "", false)
	for i := 1; i <= 4; i++ {
		ep := model.Media{Kind: model.Episode, ShowTitle: "Andor", Season: 1, Episode: i, Title: fmt.Sprint("Part ", i), DurationS: 2400}
		st.UpsertMedia(ctx, &ep)
		st.RecordPlay(ctx, ep.ID, "sam", time.Date(2025, 3, 7, 18+i, 0, 0, 0, time.Local), "plex", "", false)
	}
	if w := c.get("/year"); w.Code != 303 || w.Header().Get("Location") != fmt.Sprintf("/year/%d", time.Now().Year()) {
		t.Errorf("/year opens this year: %s", w.Header().Get("Location"))
	}
	page := c.get("/year/2025").Body.String()
	for _, want := range []string{"2025 in review", "biggest binge <b>4</b> episodes of", ">Heat</span>", ">Andor</span>", "1990s", `href="/year/2025" class="on"`} {
		if !strings.Contains(page, want) {
			t.Errorf("year page should have %q", want)
		}
	}
	if page := c.get("/year/2019").Body.String(); !strings.Contains(page, "No movies or episodes in 2019") {
		t.Error("an empty year says so")
	}

	y := buildYear(2025, []store.YearPlay{
		{At: time.Date(2025, 1, 1, 10, 0, 0, 0, time.Local).Unix(), Kind: model.Movie, Title: "A", MediaID: 1, DurationS: 3600},
		{At: time.Date(2025, 1, 2, 10, 0, 0, 0, time.Local).Unix(), Kind: model.Movie, Title: "A", MediaID: 1},
		{At: time.Date(2025, 1, 3, 10, 0, 0, 0, time.Local).Unix(), Kind: model.Episode, Title: "x", Show: "S"},
	}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local))
	if y.Streak != 3 || y.Seconds != 3600 || y.Untimed != 2 || y.TopMovies[0].Count != 2 || y.BingeN != 0 || y.Months[0].Plays != 3 {
		t.Errorf("year: %+v", y)
	}
}

func TestSearch(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.1.6")
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	ep := model.Media{Kind: model.Episode, ShowTitle: "Heathers", Season: 1, Episode: 1, Title: "Pilot"}
	st.UpsertMedia(ctx, &heat)
	st.UpsertMedia(ctx, &ep)
	w := c.do("GET", "/api/search?q=hea", nil, nil)
	var out struct {
		Items []searchResult `json:"items"`
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Items) != 2 || out.Items[0].URL != fmt.Sprintf("/title/%d", heat.ID) || out.Items[1].URL != "/show?t=Heathers" {
		t.Fatalf("suggestions: %+v", out.Items)
	}
	page := c.get("/search?q=heat").Body.String()
	if !strings.Contains(page, "Results for “heat”") || !strings.Contains(page, "<b>Heat</b>") {
		t.Errorf("search page:\n%s", page)
	}
	if page := c.get("/search?q=nothing+like+it").Body.String(); !strings.Contains(page, "☆ Add “nothing like it” as a movie") {
		t.Error("no results: offer the watchlist")
	}
	if !strings.Contains(c.get("/").Body.String(), `id="navsearch"`) {
		t.Error("every page has the search box")
	}
}

// A new show in Plex that nobody watched is found, also behind a long row of
// films with the same words, and every result opens.
func TestSearchFindsNewPlexTitles(t *testing.T) {
	ctx := context.Background()
	s, h, st := newPermServer(t)
	_ = s
	for i := 1; i <= 12; i++ {
		m := model.Media{Kind: model.Movie, Title: fmt.Sprintf("Harry Potter Film %d", i), Year: 2000 + i}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, year, grandparent_title, parent_title, parent_idx, idx, seen_at) VALUES
		('s','1','1','TV','show','plex://show/1','Harry Potter',2026,NULL,NULL,NULL,NULL,1),
		('s','2','1','TV','episode','plex://episode/2','The Boy Who Lived',2026,'Harry Potter','Season 1',1,1,1),
		('s','3','2','Films','movie','plex://movie/3','Unseen Film',2024,NULL,NULL,NULL,NULL,1),
		('s','4','3','Audiobooks','album','plex://album/4','Spoken Potter',2024,NULL,'A Reader',NULL,NULL,1)`); err != nil {
		t.Fatal(err)
	}
	owner := signIn(t, h, "10.9.7.1", "admin", "s3cret-owner")
	find := func(c *client, q string) []searchResult {
		t.Helper()
		var out struct {
			Items []searchResult `json:"items"`
		}
		w := c.do("GET", "/api/search?q="+url.QueryEscape(q), nil, nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return out.Items
	}
	l := find(owner, "harry potter")
	if len(l) != 8 || l[0].Kind != "show" || l[0].URL != "/show?t=Harry+Potter" || l[0].Label != "Show · not watched yet" {
		t.Fatalf("the show comes first: %+v", l)
	}
	if page := owner.get("/search?q=harry+potter").Body.String(); !strings.Contains(page, `href="/show?t=Harry&#43;Potter"`) && !strings.Contains(page, `href="/show?t=Harry+Potter"`) || !strings.Contains(page, "not watched yet") {
		t.Error("the search page has the show")
	}
	if w := owner.get("/show?t=Harry+Potter"); w.Code != 200 {
		t.Error("the show opens:", w.Code)
	}
	if l := find(owner, "boy who"); len(l) != 1 || l[0].URL != "/show?t=Harry+Potter&s=1" {
		t.Errorf("the episode: %+v", l)
	}
	l = find(owner, "unseen film")
	if len(l) != 1 {
		t.Fatalf("the film: %+v", l)
	}
	w := owner.get(l[0].URL)
	if to := w.Header().Get("Location"); w.Code != 303 || !strings.HasPrefix(to, "/title/") || owner.get(to).Code != 200 {
		t.Fatalf("the film opens its page: %d %s", w.Code, to)
	}
	if l = find(owner, "unseen film"); len(l) != 1 || l[0].InPlex {
		t.Errorf("once it has a page it is still there once: %+v", l)
	}

	// Someone the films library and Books are hidden from.
	st.DB.Exec(`UPDATE plex_items SET guid='plex://movie/9', title='Secret Film' WHERE rating_key='3'`)
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.Denies = []string{"books", "plexlib:2"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	kim := signIn(t, h, "10.9.7.2", "kim", "kim-password-1")
	if l := find(kim, "secret film"); len(l) != 0 {
		t.Errorf("hidden: %+v", l)
	}
	if w := kim.get("/find?kind=movie&title=Secret+Film&year=2024"); w.Code != 403 {
		t.Error("a hidden film's address opens:", w.Code)
	}
	if l := find(kim, "spoken"); len(l) != 0 {
		t.Errorf("an audiobook without Books: %+v", l)
	}
	if l := find(owner, "spoken"); len(l) != 1 || l[0].Kind != "album" {
		t.Errorf("the owner's: %+v", l)
	}
}
