package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The buttons the apps press that used to answer only with a redirect now
// answer the apps with {"ok":true,"message":...}; the browser still goes back.
func TestMoreButtonsAnswerJSON(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.4.13")
	post := func(path string, form url.Values) (int, map[string]any) {
		t.Helper()
		w := c.do("POST", path, strings.NewReader(form.Encode()),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Header().Get("Location") != "" {
			t.Fatalf("%s: %d %q %.300s", path, w.Code, w.Header().Get("Location"), w.Body.String())
		}
		if out["ok"] != true || out["message"] == "" || out["message"] == nil {
			t.Fatalf("%s: %v", path, out)
		}
		return w.Code, out
	}
	ctx := context.Background()

	_, made := post("/lists", url.Values{"name": {"Halloween"}})
	id, _ := made["id"].(float64)
	lid := int64(id)
	path, _ := made["url"].(string)
	if lid <= 0 || path != "/lists/"+strconv.FormatInt(lid, 10) || !strings.Contains(made["message"].(string), "Halloween") {
		t.Fatalf("create: %v", made)
	}
	_, ren := post(path+"/rename", url.Values{"name": {"  Spooky   season "}})
	if l, _ := st.WatchListByID(ctx, lid); l.Name != "Spooky season" || !strings.Contains(ren["message"].(string), "Spooky season") {
		t.Fatalf("rename: %v %q", ren, l.Name)
	}
	st.CreateWatchList(ctx, "Xmas", "web")
	if _, dup := post(path+"/rename", url.Values{"name": {"xmas"}}); !strings.Contains(dup["message"].(string), "already a list") {
		t.Fatalf("a taken name should be refused: %v", dup)
	}
	post(path+"/delete", nil)
	if _, ok := st.WatchListByID(ctx, lid); ok {
		t.Fatal("the list should be gone")
	}

	if _, cal := post("/calendar/link", nil); !strings.HasSuffix(cal["url"].(string), ".ics") || !strings.Contains(cal["url"].(string), "/ical/") {
		t.Fatalf("calendar link: %v", cal)
	}
	for _, p := range []string{"/recs", "/streaming/pull", "/ratings/sync", "/sync/trakt/retry", "/import/plex"} {
		post(p, url.Values{"count": {"10"}})
	}

	// The website keeps its redirects.
	w := c.do("POST", "/streaming/pull", strings.NewReader(""), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if w.Code != 303 || w.Header().Get("Location") != "/streaming" {
		t.Fatalf("browser: %d %q", w.Code, w.Header().Get("Location"))
	}
}

// The apps' For you offers the page's Where and Sort choices.
func TestRecsAPIWhereAndSort(t *testing.T) {
	h, st := newTestServer(t, "")
	ctx := context.Background()
	run := &store.RecRun{Provider: "gemini", Model: "g", Prompt: "p", Recs: []store.Rec{
		{Kind: "movie", Title: "Brazil", Year: 1985, InPlex: true},
		{Kind: "movie", Title: "Alien", Year: 1979},
		{Kind: "show", Title: "Columbo", Year: 1971, InPlex: true},
	}}
	if err := st.SaveRecRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.0.4.14")
	titles := func(q string) string {
		t.Helper()
		w := c.get("/api/recs" + q)
		var out struct {
			Items []struct {
				Title string `json:"title"`
			} `json:"items"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body.String())
		}
		var names []string
		for _, it := range out.Items {
			names = append(names, it.Title)
		}
		return strings.Join(names, ",")
	}
	for q, want := range map[string]string{
		"?sort=title":                    "Alien,Brazil,Columbo",
		"?sort=title&where=plex":         "Brazil,Columbo",
		"?sort=title&where=not-in-plex":  "Alien",
		"?sort=title&where=notplex":      "Alien",
		"?sort=year&kind=movie":          "Brazil,Alien",
		"?sort=title&where=nonsense":     "Alien,Brazil,Columbo",
		"?sort=title&where=streaming":    "Brazil,Columbo", // no services set: only what's in Plex
		"?sort=newest&where=plex&kind=x": titles("?where=plex"),
	} {
		if got := titles(q); got != want {
			t.Errorf("%s: got %s, want %s", q, got, want)
		}
	}
}

// The For you page and watchlist give the apps what their screens show,
// and still nothing from the settings.
func TestRecsPageJSONFields(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook-secret-token", SessionTTL: time.Hour, WatchedPercent: 80,
		AIIncludeAdult: true, MyServices: []string{"netflix"}, RecRefresh: 24 * time.Hour, SeerrKey: "seerr-secret-key"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	h := New(cfg, st, eng, log).Handler()
	ctx := context.Background()
	if err := st.SaveRecRun(ctx, &store.RecRun{Provider: "gemini", Model: "g", Prompt: "p", Recs: []store.Rec{{Kind: "movie", Title: "Alien", Year: 1979}}}); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.0.4.15")
	w := c.do("GET", "/recs", nil, map[string]string{"Accept": "application/json"})
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"RecMax", "LastCount", "AIIncludeAdult", "MyServices", "NextRun"} {
		if _, ok := out[k]; !ok {
			t.Errorf("recs JSON lacks %s: %.400s", k, w.Body.String())
		}
	}
	if out["AIIncludeAdult"] != true || !strings.Contains(w.Body.String(), `"MyServices":["netflix"]`) {
		t.Errorf("recs settings: %v %v", out["AIIncludeAdult"], out["MyServices"])
	}
	for _, secret := range []string{"secret", "Cfg", "Flash", "APIKey", "hook-"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("recs leaks %q", secret)
		}
	}
	w = c.do("GET", "/watchlist", nil, map[string]string{"Accept": "application/json"})
	if !strings.Contains(w.Body.String(), `"Posters"`) {
		t.Errorf("watchlist JSON should carry Posters: %.300s", w.Body.String())
	}
}
