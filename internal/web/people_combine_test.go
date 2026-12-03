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

// Plex's two names for one person become one: the same watch recorded under
// both is kept once, everything else moves, and later plays under the old
// name land on the kept one.
func TestCombiningTwoNamesForOnePerson(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	news := model.Media{Kind: model.Episode, Title: "Pilot", ShowTitle: "Andor", Season: 1, Episode: 1}
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 3}}
	st.UpsertMedia(ctx, &news)
	st.UpsertMedia(ctx, &heat)
	at := time.Now().Add(-48 * time.Hour)
	st.RecordPlay(ctx, news.ID, "Gwen", at, "plex-webhook", "", false)
	st.RecordPlay(ctx, news.ID, "gwenfederman", at.Add(40*time.Second), "tautulli-import", "", false) // the same watch
	st.RecordPlay(ctx, heat.ID, "gwenfederman", at.Add(-24*time.Hour), "tautulli-import", "", false)  // only Tautulli saw it
	st.RecordPlay(ctx, heat.ID, "Gwen", at.Add(-2*time.Hour), "plex-webhook", "", false)
	st.SetRatingFrom(ctx, heat.ID, "gwenfederman", 9, at, "test")
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", TMDB: 3, Data: []byte(`{}`)})
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"gwenfederman", "Gwen"}, true, 1)
	st.SetKV(ctx, "people|plex", fmt.Sprintf(`{"names":["Gwen","gwenfederman"],"pairs":[["Gwen","gwenfederman"]],"at":%d}`, time.Now().Unix()))
	st.SetKV(ctx, "people|settings", `{"recent_days":90,"hide":["gwenfederman"],"names":{"gwenfederman":"Mom"}}`)

	page := c.get("/settings").Body.String()
	if !strings.Contains(page, "Same person, two names.") || !strings.Contains(page, "Combine into Gwen") {
		t.Fatal("the pair should be offered")
	}
	if w := c.form("/settings/people/combine", url.Values{"keep": {"Someone"}, "other": {"gwenfederman"}}); w.Code != 303 {
		t.Fatal(w.Code)
	}
	if n := plays(t, st, "gwenfederman"); n != 2 {
		t.Fatal("a pair Plex doesn't list must not be combined")
	}
	if w := c.form("/settings/people/combine", url.Values{"keep": {"Gwen"}, "other": {"gwenfederman"}}); w.Code != 303 {
		t.Fatal(w.Code)
	}
	if p := c.get("/settings").Body.String(); strings.Contains(p, "Stopped at") || strings.Contains(p, "Nothing to combine") {
		i := strings.Index(p, `class="flash"`)
		t.Fatalf("combine said: %s", p[i:i+300])
	}
	if got, want := plays(t, st, "Gwen"), 3; got != want || plays(t, st, "gwenfederman") != 0 {
		t.Fatalf("Gwen has %d plays, want %d (the double-recorded one kept once)", got, want)
	}
	if r := st.Rating(ctx, heat.ID, "Gwen"); r != 9 {
		t.Fatalf("rating: %v", r)
	}
	if rules, _ := st.ActiveDeleteRules(ctx); len(rules) != 1 || len(rules[0].Users) != 1 || rules[0].Users[0] != "Gwen" {
		t.Fatalf("rule people: %+v", rules)
	}
	// A later Tautulli import under the old name lands on Gwen.
	if ok, _ := st.RecordPlay(ctx, news.ID, "gwenfederman", at.Add(30*24*time.Hour), "tautulli-import", "", false); !ok || plays(t, st, "Gwen") != 4 {
		t.Fatal("plays under the old name should be recorded under the kept one")
	}
	page = c.get("/settings").Body.String()
	if strings.Contains(page, "Same person, two names.") || strings.Contains(page, `value="gwenfederman"`) {
		t.Error("once combined, the old name is gone from People")
	}
	if !strings.Contains(page, `name="alias" value="Mom"`) {
		t.Error("the display name carries over")
	}
}

func plays(t *testing.T, st *store.Store, user string) int {
	t.Helper()
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM plays WHERE user = ?`, user).Scan(&n)
	return n
}
