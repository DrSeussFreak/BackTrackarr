package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The apps' For you: each card says what it can do, and every action
// answers in JSON instead of sending the app to a web page.
func TestRecsAPIActions(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80, RecRefresh: 24 * time.Hour,
		Arr: []config.ArrInstance{{Kind: "radarr", Name: "radarr"}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	h := New(cfg, st, eng, log).Handler()
	ctx := context.Background()
	run := &store.RecRun{User: "", Provider: "gemini", Model: "g", Prompt: "p", Recs: []store.Rec{
		{Kind: "movie", Title: "Paths of Glory", Year: 1957, Reason: "Kubrick"},
		{Kind: "show", Title: "Red Dwarf", Year: 1988, Reason: "Sci-fi"},
	}}
	if err := st.SaveRecRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.0.4.9")
	list := func() (out struct {
		Items []struct {
			ID          int64  `json:"id"`
			Title       string `json:"title"`
			OnWatchlist bool   `json:"on_watchlist"`
		} `json:"items"`
		AddTo map[string][]string `json:"add_to"`
		Seerr bool                `json:"seerr"`
	}) {
		w := c.get("/api/recs")
		if w.Code != 200 {
			t.Fatalf("recs: %d %s", w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return
	}
	l := list()
	if len(l.Items) != 2 || l.Items[0].OnWatchlist || l.Items[1].OnWatchlist || len(l.AddTo["movie"]) != 1 || l.AddTo["movie"][0] != "radarr" || len(l.AddTo["show"]) != 0 || l.Seerr {
		t.Fatalf("recs: %+v", l)
	}
	msg := func(w interface {
		Result() *http.Response
	}) string {
		var m struct {
			OK      bool   `json:"ok"`
			Message string `json:"message"`
		}
		res := w.Result()
		if res.StatusCode != 200 || res.Header.Get("Location") != "" {
			t.Fatalf("an app action should answer 200 with JSON, got %d to %q", res.StatusCode, res.Header.Get("Location"))
		}
		if err := json.NewDecoder(res.Body).Decode(&m); err != nil || !m.OK || m.Message == "" {
			t.Fatalf("answer: %+v %v", m, err)
		}
		return m.Message
	}

	// Want to watch.
	if m := msg(c.form("/api/watchlist/add", url.Values{"kind": {"movie"}, "title": {"Paths of Glory"}, "year": {"1957"}})); m != "Added Paths of Glory to your watchlist." {
		t.Fatalf("watchlist: %q", m)
	}
	for _, it := range list().Items {
		if it.OnWatchlist != (it.Title == "Paths of Glory") {
			t.Fatalf("on_watchlist wrong for %s", it.Title)
		}
	}
	// Ignore.
	id := strconv.FormatInt(run.Recs[1].ID, 10)
	if m := msg(c.form("/api/recs/"+id+"/ignore", nil)); m == "" {
		t.Fatal("ignore")
	}
	if l := list(); len(l.Items) != 1 || l.Items[0].Title != "Paths of Glory" {
		t.Fatalf("ignored title should leave the list: %+v", l.Items)
	}
	// Already watched.
	id = strconv.FormatInt(run.Recs[0].ID, 10)
	msg(c.form("/api/recs/"+id+"/watched", nil))
	if l := list(); len(l.Items) != 0 {
		t.Fatalf("a watched title should leave the list: %+v", l.Items)
	}
	// The website still goes back to its page.
	if w := c.form("/watchlist/add", url.Values{"kind": {"show"}, "title": {"Red Dwarf"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("website add: %d", w.Code)
	}
}

// Any of the website's buttons answers an app that asks for JSON.
func TestWebsiteButtonsAnswerJSON(t *testing.T) {
	h, _ := newTestServer(t, "")
	c := newClient(t, h, "10.0.4.10")
	w := c.do("POST", "/watchlist/add", strings.NewReader(url.Values{"kind": {"movie"}, "title": {"Heat"}, "year": {"1995"}}.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"message":"Added Heat to your watchlist."`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

// Thousands of ignored titles (an imported watchlist) don't all land on the
// page: the latest 200 show, and a search finds the rest.
func TestManyIgnoredTitles(t *testing.T) {
	h, st := newTestServer(t, "")
	ctx := context.Background()
	for i := 0; i < 250; i++ {
		if err := st.IgnoreRec(ctx, "", "movie", "Film "+strconv.Itoa(i), 2000); err != nil {
			t.Fatal(err)
		}
	}
	c := newClient(t, h, "10.0.4.12")
	body := c.get("/recs").Body.String()
	if !strings.Contains(body, "250 titles ignored") || !strings.Contains(body, "Showing the 200 most recent") || strings.Count(body, "/recs/unignore") != 200 {
		t.Fatalf("page: %d restore buttons", strings.Count(body, "/recs/unignore"))
	}
	body = c.get("/recs?ignored=film+7").Body.String()
	// Film 7 and Film 70-79: 11 matches.
	if !strings.Contains(body, "11 matches") || strings.Count(body, "/recs/unignore") != 11 {
		t.Fatalf("search: %d restore buttons", strings.Count(body, "/recs/unignore"))
	}
}
