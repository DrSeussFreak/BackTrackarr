package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// One fake server answers as Lidarr, Readarr, Mylar3, Prowlarr and Bazarr,
// each checking its own key.
func fakeMoreArrs(t *testing.T, day string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-Api-Key") + r.URL.Query().Get("apikey")
		send := func(v any) { json.NewEncoder(w).Encode(v) }
		switch {
		case r.URL.Path == "/lidarr/api/v1/calendar" && key == "lk":
			send([]M{{"title": "New Album", "releaseDate": day + "T00:00:00Z", "artist": M{"artistName": "The Band"}, "statistics": M{"percentOfTracks": 100}}})
		case r.URL.Path == "/readarr/api/v1/calendar" && key == "rk":
			send([]M{{"title": "A Novel", "releaseDate": day + "T00:00:00Z", "author": M{"authorName": "An Author"}}})
		case r.URL.Path == "/mylar/api" && key == "mk" && r.URL.Query().Get("cmd") == "getUpcoming":
			// As the real Mylar3 answers: a bare list, not wrapped in success and data.
			send([]M{{"ComicName": "SAGA", "DisplayComicName": "Saga", "IssueNumber": "67", "ComicID": "1", "IssueID": "2", "IssueDate": day, "Status": "Wanted"}})
		case r.URL.Path == "/mylar/api": // and its answer to a wrong key: 200, success false
			send(M{"success": false, "error": M{"code": 460, "message": "Incorrect API key"}})
		case r.URL.Path == "/prowlarr/api/v1/health" && key == "pk":
			send([]M{{"type": "warning", "message": "Indexers unavailable due to failures: Example"}})
		case r.URL.Path == "/bazarr/api/badges" && key == "bk":
			send(M{"episodes": 3, "movies": 1, "providers": 0})
		default:
			http.Error(w, "no", http.StatusUnauthorized)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

type M = map[string]any

func TestMoreArrsOnCalendarAndHealth(t *testing.T) {
	when := time.Now().UTC().AddDate(0, 0, 3)
	base := fakeMoreArrs(t, when.Format("2006-01-02"))
	cfg := &config.Config{More: config.MoreArrs{
		LidarrURL: base + "/lidarr", LidarrKey: "lk", ReadarrURL: base + "/readarr", ReadarrKey: "rk",
		MylarURL: base + "/mylar", MylarKey: "mk", ProwlarrURL: base + "/prowlarr", ProwlarrKey: "pk",
		BazarrURL: base + "/bazarr", BazarrKey: "bk",
	}}
	e, _, _ := testEngine(t, newFakePlex("m1"), cfg)
	ctx := context.Background()
	cal := e.Calendar(ctx, time.Now(), time.Now().AddDate(0, 0, 10))
	if cal.NoArr || cal.Problem != "" || len(cal.Items) != 3 {
		t.Fatalf("calendar: %+v", cal)
	}
	got := map[string]ComingSoon{}
	for _, it := range cal.Items {
		got[it.Kind] = it
	}
	if a := got["album"]; a.Title != "The Band" || a.Detail != "New Album" || !a.Here || a.From != "Lidarr" {
		t.Errorf("album: %+v", a)
	}
	if b := got["book"]; b.Title != "A Novel" || b.Detail != "by An Author" || b.Here {
		t.Errorf("book: %+v", b)
	}
	if c := got["comic"]; c.Title != "Saga" || c.Detail != "#67" || c.What != "new issue" {
		t.Errorf("comic: %+v", c)
	}

	moreHealthCache.Lock()
	moreHealthCache.at = time.Time{}
	moreHealthCache.Unlock()
	h := e.MoreArrHealth(ctx)
	if len(h) != 2 || h[0].OK || !strings.Contains(h[0].Details[0], "Indexers unavailable") {
		t.Fatalf("prowlarr: %+v", h)
	}
	if h[1].OK || h[1].Headline != "3 episodes and 1 movie are missing subtitles." {
		t.Errorf("bazarr: %+v", h[1])
	}
}

func TestMoreCalendarSaysWhichAppFailed(t *testing.T) {
	base := fakeMoreArrs(t, "2026-01-01")
	cfg := &config.Config{More: config.MoreArrs{LidarrURL: base + "/lidarr", LidarrKey: "wrong"}}
	e, _, _ := testEngine(t, newFakePlex("m1"), cfg)
	cal := e.Calendar(context.Background(), time.Now(), time.Now().AddDate(0, 0, 10))
	if cal.NoArr || !strings.Contains(cal.Problem, "Lidarr") {
		t.Errorf("%+v", cal)
	}
}

func TestMylarOnCalendar(t *testing.T) {
	when := time.Now().UTC().AddDate(0, 0, 3)
	base := fakeMoreArrs(t, when.Format("2006-01-02"))
	for key, want := range map[string]string{"mk": "", "wrong": "Mylar3"} {
		cfg := &config.Config{More: config.MoreArrs{MylarURL: base + "/mylar", MylarKey: key}}
		e, _, _ := testEngine(t, newFakePlex("m1"), cfg)
		cal := e.Calendar(context.Background(), time.Now(), time.Now().AddDate(0, 0, 10))
		if want == "" && (cal.Problem != "" || len(cal.Items) != 1 || cal.Items[0].Title != "Saga") {
			t.Errorf("a bare list from Mylar3: %+v", cal)
		}
		if want != "" && (!strings.Contains(cal.Problem, want) || len(cal.Items) != 0) {
			t.Errorf("a refused key: %+v", cal)
		}
	}
}

func TestTestAppKnowsTheNewArrs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/system/status" && r.Header.Get("X-Api-Key") == "k":
			w.Write([]byte(`{"instanceName":"Lidarr"}`))
		case r.URL.Path == "/api/system/status" && r.Header.Get("X-Api-Key") == "k":
			w.Write([]byte(`{"data":{"bazarr_version":"1.5"}}`))
		case r.URL.Path == "/api" && r.URL.Query().Get("apikey") == "k":
			w.Write([]byte(`{"success":true}`))
		case r.URL.Path == "/api": // Mylar3's answer to a wrong key
			w.Write([]byte(`{"success":false,"error":{"message":"API key not set or incorrect"}}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	for _, kind := range []string{"lidarr", "readarr", "prowlarr", "bazarr", "mylar"} {
		if _, err := TestApp(context.Background(), kind, srv.URL, "k"); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
		if _, err := TestApp(context.Background(), kind, srv.URL, "bad"); err == nil {
			t.Errorf("%s: a bad key passed", kind)
		}
	}
}

func TestWithCommas(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 28899: "28,899", 1234567: "1,234,567", -4500: "-4,500"} {
		if got := withCommas(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
	if got := countOf(28899, "episode", "episodes"); got != "28,899 episodes" {
		t.Errorf("%q", got)
	}
}
