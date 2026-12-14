package web

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The whole-show box is on the page for shows only, saves with the rule, and
// Frontarr can read and set it; an older Frontarr that doesn't send it
// leaves it as it was.
func TestWholeShowBoxAndFrontarr(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	st.SaveArrItem(ctx, store.ArrItem{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Wayne", Year: 2019, TVDB: 11, Data: []byte(`{}`)})
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 3, Data: []byte(`{}`)})
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 3}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "Scotty", time.Now().Add(-time.Hour), "plex-webhook", "", false)

	page := c.get("/autodelete").Body.String()
	if !strings.Contains(page, `name="whole|sonarr|5"`) || strings.Contains(page, `name="whole|radarr|7"`) {
		t.Fatal("the whole-show box is for shows only")
	}
	// The apps draw the same page from blocks, so the box is there too.
	if b := c.do("GET", "/autodelete", nil, map[string]string{"Accept": "application/json", "X-View": "blocks"}).Body.String(); !strings.Contains(b, `whole|sonarr|5`) {
		t.Fatal("the apps' page should carry the whole-show box")
	}
	// Only the whole-show box ticked, nobody typed: the default people are used.
	c.form("/autodelete/rules", url.Values{"row": {"sonarr|5"}, "default_people": {"Scotty"},
		"was|sonarr|5": {"false||60"}, "whole|sonarr|5": {"1"}, "people|sonarr|5": {""}, "grace|sonarr|5": {"60"}})
	rules, _ := st.ActiveDeleteRules(ctx)
	if len(rules) != 1 || rules[0].Enabled || !rules[0].WholeSeries || len(rules[0].Users) != 1 || rules[0].Users[0] != "Scotty" {
		t.Fatalf("saved: %+v", rules)
	}
	if page := c.get("/autodelete").Body.String(); !strings.Contains(page, `name="whole|sonarr|5" value="1" checked`) || !strings.Contains(page, `value="false|scotty|60|whole"`) {
		t.Fatal("the saved box should show ticked")
	}

	read := func() frontarrRule {
		t.Helper()
		w := c.do("GET", "/api/frontarr/autodelete?kind=show&tvdb=11", nil, nil)
		var g struct{ Rules []frontarrRule }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &g) != nil || len(g.Rules) != 1 {
			t.Fatal(w.Code, w.Body.String())
		}
		return g.Rules[0]
	}
	post := func(body string) int {
		return c.do("POST", "/api/frontarr/autodelete", strings.NewReader(body), map[string]string{"Content-Type": "application/json"}).Code
	}
	if r := read(); r.WholeSeries == nil || !*r.WholeSeries {
		t.Fatalf("Frontarr should see it on: %+v", r)
	}
	// An older Frontarr saves without the field: it stays on.
	if code := post(`{"instance":"sonarr","arr_id":5,"enabled":true,"users":["Scotty"],"wait_minutes":5}`); code != 200 {
		t.Fatal(code)
	}
	if r := read(); !*r.WholeSeries || !r.Enabled {
		t.Fatalf("kept: %+v", r)
	}
	if code := post(`{"instance":"sonarr","arr_id":5,"enabled":true,"users":["Scotty"],"wait_minutes":5,"whole_series":false}`); code != 200 {
		t.Fatal(code)
	}
	if r := read(); *r.WholeSeries {
		t.Fatalf("switched off: %+v", r)
	}
	if code := post(`{"instance":"sonarr","arr_id":5,"enabled":false,"users":[],"whole_series":true}`); code != 400 {
		t.Fatal("whole show with nobody chosen:", code)
	}
	// A movie's rule doesn't carry the field at all.
	w := c.do("GET", "/api/frontarr/autodelete?kind=movie&tmdb=3", nil, nil)
	if strings.Contains(w.Body.String(), "whole_series") {
		t.Fatal("movies have no whole show:", w.Body.String())
	}
}
