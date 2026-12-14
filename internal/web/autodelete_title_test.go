package web

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A show's and a movie's own page carry their auto-delete choice, and it
// can be saved from there, on the website and from the apps.
func TestAutoDeleteOnTitlePages(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	st.SaveArrItem(ctx, store.ArrItem{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Wayne", Year: 2019, TVDB: 11, Data: []byte(`{}`)})
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 3, Data: []byte(`{}`)})
	ep := model.Media{Kind: model.Episode, Title: "Get Some Then", ShowTitle: "Wayne", Season: 1, Episode: 1, ShowIDs: model.IDs{TVDB: 11}}
	st.UpsertMedia(ctx, &ep)
	st.RecordPlay(ctx, ep.ID, "Scotty", time.Now().Add(-time.Hour), "plex-webhook", "", false)
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 3}}
	st.UpsertMedia(ctx, &heat)
	st.RecordPlay(ctx, heat.ID, "Scotty", time.Now().Add(-time.Hour), "plex-webhook", "", false)

	// The show's page: both switches, off; the season page has neither.
	page := c.get("/show?t=Wayne").Body.String()
	for _, want := range []string{`action="/autodelete/title"`, `name="arr_id" value="5"`, "Delete each episode after it", "Delete the whole show when finished", `name="users" value="Scotty"`, "Auto-delete is switched off"} {
		if !strings.Contains(page, want) {
			t.Errorf("show page should contain %q", want)
		}
	}
	if p := c.get("/show?t=Wayne&s=1").Body.String(); strings.Contains(p, "/autodelete/title") {
		t.Error("a season's page has no auto-delete form")
	}
	// The movie's page: one switch.
	mp := c.get("/title/" + strconv.FormatInt(heat.ID, 10)).Body.String()
	if !strings.Contains(mp, `name="arr_id" value="7"`) || strings.Contains(mp, "whole show") || !strings.Contains(mp, "Delete after it") {
		t.Error("movie page: one switch and no whole show")
	}

	// Saving from the show's page returns to it.
	w := c.form("/autodelete/title", url.Values{"instance": {"sonarr"}, "arr_id": {"5"}, "whole": {"1"}, "users": {"Scotty"}, "grace": {"30"}, "back": {"/show?t=Wayne"}})
	if w.Code != 303 || w.Header().Get("Location") != "/show?t=Wayne" {
		t.Fatalf("save: %d %s", w.Code, w.Header().Get("Location"))
	}
	r, _ := st.DeleteRuleOf(ctx, "sonarr", 5)
	if r.Enabled || !r.WholeSeries || len(r.Users) != 1 || r.GraceMinutes != 30 {
		t.Fatalf("saved: %+v", r)
	}
	if p := c.get("/show?t=Wayne").Body.String(); !strings.Contains(p, `name="whole" value="1" checked`) || !strings.Contains(p, `name="users" value="Scotty" checked`) {
		t.Error("the saved choice should show on the page")
	}

	// The apps get the same choice with the show, and save it the same way.
	var show struct {
		Info struct {
			AutoDelete struct {
				On     bool
				People []string
				Rules  []struct {
					Instance    string
					ArrID       int64 `json:"arr_id"`
					Kind        string
					Enabled     bool
					WholeSeries bool `json:"whole_series"`
					Users       []string
					WaitMinutes int `json:"wait_minutes"`
				}
			} `json:"autodelete"`
		}
	}
	a := c.do("GET", "/api/show?t=Wayne", nil, nil)
	if a.Code != 200 || json.Unmarshal(a.Body.Bytes(), &show) != nil {
		t.Fatal(a.Code, a.Body.String())
	}
	ad := show.Info.AutoDelete
	if len(ad.Rules) != 1 || ad.Rules[0].ArrID != 5 || !ad.Rules[0].WholeSeries || ad.Rules[0].Enabled || ad.Rules[0].WaitMinutes != 30 || len(ad.People) != 1 || ad.On {
		t.Fatalf("api: %+v", ad)
	}
	post := func(v url.Values) (int, string) {
		w := c.do("POST", "/api/autodelete", strings.NewReader(v.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
		return w.Code, w.Body.String()
	}
	if code, body := post(url.Values{"instance": {"sonarr"}, "arr_id": {"5"}, "enabled": {"1"}, "whole": {"1"}}); code != 400 || !strings.Contains(body, "Tick who has to watch it first") {
		t.Fatal("nobody chosen:", code, body)
	}
	if code, body := post(url.Values{"instance": {"sonarr"}, "arr_id": {"5"}, "enabled": {"1"}, "whole": {"1"}, "users": {"Scotty", "Nobody"}, "grace": {"0"}}); code != 200 || !strings.Contains(body, "whole show goes once") {
		t.Fatal(code, body)
	}
	if r, _ := st.DeleteRuleOf(ctx, "sonarr", 5); !r.Enabled || !r.WholeSeries || len(r.Users) != 1 || r.GraceMinutes != 0 {
		t.Fatalf("saved from the app: %+v", r)
	}
	// A movie can't be given a whole show, and switching all off clears it.
	post(url.Values{"instance": {"radarr"}, "arr_id": {"7"}, "enabled": {"1"}, "whole": {"1"}, "users": {"Scotty"}})
	if r, _ := st.DeleteRuleOf(ctx, "radarr", 7); !r.Enabled || r.WholeSeries {
		t.Fatalf("movie: %+v", r)
	}
	if code, body := post(url.Values{"instance": {"sonarr"}, "arr_id": {"5"}, "users": {"Scotty"}}); code != 200 || !strings.Contains(body, "won't be deleted") {
		t.Fatal(code, body)
	}
	if code, _ := post(url.Values{"instance": {"sonarr"}, "arr_id": {"99"}, "enabled": {"1"}, "users": {"Scotty"}}); code != 400 {
		t.Fatal("a title that isn't there:", code)
	}
}
