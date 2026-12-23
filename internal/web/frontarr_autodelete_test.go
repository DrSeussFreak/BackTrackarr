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
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestFrontarrSetsAutoDelete(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 3}}
	st.UpsertMedia(ctx, &heat)
	st.RecordPlay(ctx, heat.ID, "Gwen", time.Now().Add(-time.Hour), "plex-webhook", "", false)
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 3, Data: []byte(`{}`)})
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr_2", ArrID: 9, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 3, Data: []byte(`{}`)})

	type got struct {
		On     bool
		People []string
		Rules  []frontarrRule
	}
	read := func() got {
		w := c.do("GET", "/api/frontarr/autodelete?kind=movie&tmdb=3", nil, nil)
		var g got
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &g) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return g
	}
	g := read()
	if len(g.Rules) != 2 || g.Rules[0].Enabled || len(g.People) != 1 || g.People[0] != "Gwen" {
		t.Fatalf("both copies, nothing on yet, Gwen to choose: %+v", g)
	}
	post := func(body string) int {
		return c.do("POST", "/api/frontarr/autodelete", strings.NewReader(body), map[string]string{"Content-Type": "application/json"}).Code
	}
	if code := post(`{"instance":"radarr","arr_id":7,"enabled":true,"users":["Nobody"],"wait_minutes":60}`); code != 400 {
		t.Fatal("someone unknown can't be chosen:", code)
	}
	if code := post(`{"instance":"radarr","arr_id":7,"enabled":true,"users":["Gwen"],"wait_minutes":120}`); code != 200 {
		t.Fatal(code)
	}
	if r := read().Rules[0]; !r.Enabled || r.WaitMinutes != 120 || len(r.Users) != 1 {
		t.Fatalf("saved: %+v", r)
	}
	if code := post(`{"instance":"radarr","arr_id":99,"enabled":false}`); code != 400 {
		t.Fatal("a title that isn't there:", code)
	}
	if w := c.do("GET", "/api/frontarr/autodelete?kind=album&tmdb=3", nil, nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
}

// A show's newest episodes to keep, and Keep on one file, from Frontarr.
func TestFrontarrKeepsEpisodes(t *testing.T) {
	ctx := context.Background()
	sonarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/episode":
			io.WriteString(w, `[{"id":1,"seasonNumber":1,"episodeNumber":1,"episodeFileId":10,"hasFile":true},{"id":2,"seasonNumber":1,"episodeNumber":2,"episodeFileId":20,"hasFile":true}]`)
		case "/api/v3/episodefile":
			io.WriteString(w, `[]`)
		default:
			t.Error("asked for", r.Method, r.URL.Path)
		}
	}))
	defer sonarr.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: 24 * time.Hour, WatchedPercent: 80,
		Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: sonarr.URL, APIKey: "k"}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(ctx, cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.7")
	st.SaveArrItem(ctx, store.ArrItem{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Andor", TVDB: 393189, Data: []byte(`{}`)})
	for ep := 1; ep <= 2; ep++ {
		m := model.Media{Kind: model.Episode, Title: "Ep", ShowTitle: "Andor", Season: 1, Episode: ep, ShowIDs: model.IDs{TVDB: 393189}}
		st.UpsertMedia(ctx, &m)
		st.RecordPlay(ctx, m.ID, "Gwen", time.Now().Add(-time.Hour), "test", "", false)
	}
	post := func(path, body string) int {
		return c.do("POST", path, strings.NewReader(body), map[string]string{"Content-Type": "application/json"}).Code
	}
	files := func() (out struct{ Files []frontarrWaiting }) {
		w := c.do("GET", "/api/frontarr/autodelete/waiting?instance=sonarr&arr_id=5", nil, nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return
	}
	if code := post("/api/frontarr/autodelete", `{"instance":"sonarr","arr_id":5,"enabled":true,"users":["Gwen"],"wait_minutes":1440,"keep_last":1}`); code != 200 {
		t.Fatal(code)
	}
	// An older Frontarr that doesn't know the number leaves it as it was.
	if code := post("/api/frontarr/autodelete", `{"instance":"sonarr","arr_id":5,"enabled":true,"users":["Gwen"],"wait_minutes":1440}`); code != 200 {
		t.Fatal(code)
	}
	if r, _ := st.DeleteRuleOf(ctx, "sonarr", 5); r.KeepLast != 1 {
		t.Fatalf("%+v", r)
	}
	g := files().Files
	if len(g) != 1 || g[0].Item != "S01E01" || g[0].Kept || g[0].Due < time.Now().Add(22*time.Hour).Unix() {
		t.Fatalf("episode 1 goes in about a day, 2 stays: %+v", g)
	}
	if code := post("/api/frontarr/autodelete/keep", `{"instance":"sonarr","arr_id":5,"key":"arr|sonarr|series|20","keep":true}`); code != 404 {
		t.Error("a file that isn't going was named:", code)
	}
	keep := `{"instance":"sonarr","arr_id":5,"key":"` + g[0].Key + `","keep":`
	if code := post("/api/frontarr/autodelete/keep", keep+`true}`); code != 200 {
		t.Fatal(code)
	}
	if g = files().Files; len(g) != 1 || !g[0].Kept {
		t.Fatalf("kept: %+v", g)
	}
	if code := post("/api/frontarr/autodelete/keep", keep+`false}`); code != 200 {
		t.Fatal(code)
	}
	if g = files().Files; len(g) != 1 || g[0].Kept {
		t.Fatalf("allowed again: %+v", g)
	}
	if code := post("/api/frontarr/autodelete", `{"instance":"sonarr","arr_id":5,"enabled":true,"users":["Gwen"],"keep_last":-4}`); code != 400 {
		t.Error("a bad number was taken:", code)
	}
}
