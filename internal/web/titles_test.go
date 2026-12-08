package web

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestTitlePagesAndMarkWatched(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	var first model.Media
	for i := 1; i <= 3; i++ {
		m := model.Media{Kind: model.Episode, ShowTitle: "Dark & Light", Season: 1, Episode: i, Title: fmt.Sprintf("Part %d", i), ShowIDs: model.IDs{TVDB: 77}}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			first = m
			st.RecordPlay(ctx, m.ID, "sam", time.Unix(1700000000, 0), "plex-webhook", "TV", false)
			st.SetRating(ctx, m.ID, "sam", 8, time.Unix(1700000100, 0))
		}
	}
	movie := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	st.UpsertMedia(ctx, &movie)
	st.SaveArrItem(ctx, store.ArrItem{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Dark & Light", TVDB: 77, Monitored: true,
		Data: []byte(`{"titleSlug":"dark-and-light"}`)})

	// Title pages link out, and say where your own copy is.
	if page := c.get(fmt.Sprintf("/title/%d", movie.ID)).Body.String(); !strings.Contains(page, `href="https://www.imdb.com/title/tt0113277/"`) {
		t.Errorf("movie page should link IMDb:\n%s", page)
	}
	if page := c.get("/show?t=" + url.QueryEscape("Dark & Light")).Body.String(); !strings.Contains(page, `href="https://thetvdb.com/dereferrer/series/77"`) ||
		!strings.Contains(page, "In your library") || !strings.Contains(page, "<b>sonarr</b>") {
		t.Errorf("show page should link TVDB and show Sonarr:\n%s", page)
	}

	// History links every part of a title.
	hist := c.get("/history").Body.String()
	for _, want := range []string{`href="/show?t=Dark+%26+Light"`, `href="/show?t=Dark+%26+Light&amp;s=1"`, fmt.Sprintf(`href="/title/%d"`, first.ID)} {
		if !strings.Contains(hist, want) {
			t.Errorf("history should link %s", want)
		}
	}
	show := c.get("/show?t=" + url.QueryEscape("Dark & Light")).Body.String()
	if !strings.Contains(show, "1 <span class=\"muted small\">of 3</span>") || !strings.Contains(show, "Season 1</a>") || !strings.Contains(show, "s rating</div>") {
		t.Errorf("show page:\n%s", show)
	}
	season := c.get("/show?t=" + url.QueryEscape("Dark & Light") + "&s=1").Body.String()
	if strings.Count(season, "Mark watched</a>") != 2 || !strings.Contains(season, "Part 1</a>") {
		t.Errorf("season page should offer the two unwatched episodes:\n%s", season)
	}
	// Mark as unwatched: offered for the watched episode, previewed, then done.
	seasonSam := c.get("/show?t=" + url.QueryEscape("Dark & Light") + "&s=1&user=sam").Body.String()
	if strings.Count(seasonSam, "Mark unwatched</a>") != 1 || !strings.Contains(seasonSam, "Mark as unwatched…") {
		t.Errorf("season page should offer Mark as unwatched for sam's episode:\n%s", seasonSam)
	}
	prev := c.get("/unmark?kind=season&show=" + url.QueryEscape("Dark & Light") + "&season=1&episode=1&user=sam&back=/history").Body.String()
	if !strings.Contains(prev, "Plays removed</td><td><b>1</b>") || !strings.Contains(prev, "Not changed") {
		t.Errorf("unmark preview:\n%s", prev)
	}
	if s, _ := st.Stats(ctx, "sam"); s.Episodes != 1 {
		t.Fatal("the preview must not change anything")
	}
	if w := c.form("/unmark", url.Values{"kind": {"season"}, "show": {"Dark & Light"}, "season": {"1"}, "episode": {"1"}, "user": {"sam"}, "back": {"/history"}}); w.Code != 303 {
		t.Fatalf("unmark: %d", w.Code)
	}
	if s, _ := st.Stats(ctx, "sam"); s.Episodes != 0 {
		t.Fatal("Mark as unwatched should remove sam's play")
	}
	st.RecordPlay(ctx, first.ID, "sam", time.Unix(1700000000, 0), "manual", "TV", false)
	ep := c.get(fmt.Sprintf("/title/%d", first.ID)).Body.String()
	// (Removed above, then marked again by hand, so it now reads "manual".)
	if !strings.Contains(ep, "1×") || !strings.Contains(ep, "manual") || !strings.Contains(ep, "8.0") || !strings.Contains(ep, "Mark as unwatched…") {
		t.Errorf("episode page:\n%s", ep)
	}
	if w := c.get("/show?t=Nope"); w.Code != 404 {
		t.Errorf("unknown show: %d", w.Code)
	}
	if w := c.get("/title/99999"); w.Code != 404 {
		t.Errorf("unknown title: %d", w.Code)
	}
	if w := c.get("/find?kind=movie&title=Heat&year=1995"); w.Code != 303 || w.Header().Get("Location") != fmt.Sprintf("/title/%d", movie.ID) {
		t.Errorf("find: %d %s", w.Code, w.Header().Get("Location"))
	}

	// The preview says what will happen, and changes nothing.
	q := url.Values{"kind": {"season"}, "show": {"Dark & Light"}, "season": {"1"}, "user": {"sam"}, "when": {"now"}, "back": {"/show?t=Dark+%26+Light&s=1"}}
	pre := c.get("/mark?" + q.Encode()).Body.String()
	if !strings.Contains(pre, "Recorded here</td><td><b>2</b>") || !strings.Contains(pre, "Already recorded, left alone</td><td>1") || !strings.Contains(pre, "Marked watched in Plex</td><td><b>0</b>") {
		t.Errorf("preview:\n%s", pre)
	}
	if strings.Contains(pre, `name="plex"`) {
		t.Error("with nothing to change in Plex, there is no Plex box")
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM plays`).Scan(&n)
	if n != 1 {
		t.Fatalf("the preview recorded plays: %d", n)
	}
	if w := c.form("/mark", q); w.Code != 303 {
		t.Fatalf("mark: %d", w.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for n != 3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		st.DB.QueryRow(`SELECT COUNT(*) FROM plays`).Scan(&n)
	}
	if n != 3 {
		t.Fatalf("plays after marking the season: %d", n)
	}
	// One movie, on a picked date. A return address off this site is ignored.
	mq := url.Values{"kind": {"movie"}, "id": {fmt.Sprint(movie.ID)}, "user": {"sam"}, "when": {"at"}, "at": {"2020-05-01T21:30"}, "back": {"//evil.example"}}
	w := c.form("/mark", mq)
	if w.Code != 303 || w.Header().Get("Location") != "/history" {
		t.Fatalf("movie mark: %d %s", w.Code, w.Header().Get("Location"))
	}
	plays, _ := st.MediaPlays(ctx, movie.ID, "sam")
	if len(plays) != 1 || time.Unix(plays[0].WatchedAt, 0).Format("2006-01-02T15:04") != "2020-05-01T21:30" {
		t.Fatalf("movie plays: %+v", plays)
	}
}
