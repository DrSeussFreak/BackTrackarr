package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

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
