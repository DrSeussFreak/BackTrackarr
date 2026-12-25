package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestAutoDeleteCatalogHasARulePerTitle(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	for _, it := range []store.ArrItem{
		{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Andor", Year: 2022, TVDB: 1, Data: []byte(`{}`)},
		{Instance: "sonarr", ArrID: 6, Kind: "series", Title: "Jeopardy!", TVDB: 2, Data: []byte(`{}`)},
		{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 3, Data: []byte(`{}`)},
	} {
		if _, err := st.SaveArrItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	// Someone with plays, so there is a main person to fall back on.
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 3}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "sam", time.Unix(1700000000, 0), "test", "", false)

	page := c.get("/autodelete").Body.String()
	for _, want := range []string{"Your shows and movies", `name="on|sonarr|5"`, `name="people|radarr|7"`, "Showing 1 to 3 of 3", `name="default_people" class="people" value="sam"`} {
		if !strings.Contains(page, want) {
			t.Errorf("catalog should contain %q", want)
		}
	}
	// Filters: movies only, one instance, a search.
	if p := c.get("/autodelete?kind=movie").Body.String(); strings.Contains(p, "Andor") || !strings.Contains(p, "Heat") {
		t.Error("movies only should hide shows")
	}
	if p := c.get("/autodelete?instance=sonarr&q=jeop").Body.String(); strings.Contains(p, "Andor") || !strings.Contains(p, "Jeopardy!") || !strings.Contains(p, "Showing 1 to 1 of 1") {
		t.Error("instance and search filters")
	}

	// One save, three titles, each with its own rule.
	form := url.Values{"row": {"sonarr|5", "sonarr|6", "radarr|7"}, "return": {"?kind=series"}, "default_people": {"sam"},
		"was|sonarr|5": {"false||24"}, "on|sonarr|5": {"1"}, "people|sonarr|5": {"Alex, Sam"}, "grace|sonarr|5": {"3"},
		"was|sonarr|6": {"false||24"}, "on|sonarr|6": {"1"}, "people|sonarr|6": {""}, "grace|sonarr|6": {"0"}, // ticked, nobody chosen
		"was|radarr|7": {"false||24"}, "people|radarr|7": {""}, "grace|radarr|7": {"24"}} // untouched
	w := c.form("/autodelete/rules", form)
	if w.Code != 303 || w.Header().Get("Location") != "/autodelete?kind=series" {
		t.Fatalf("save: %d %s", w.Code, w.Header().Get("Location"))
	}
	rules, _ := st.ActiveDeleteRules(ctx)
	got := map[string]string{}
	for _, r := range rules {
		got[r.Title] = strings.Join(r.Users, "+") + "/" + string(rune('0'+r.GraceMinutes))
	}
	if len(got) != 2 || got["Andor"] != "Alex+Sam/3" || got["Jeopardy!"] != "sam/0" {
		t.Fatalf("rules: %v", got)
	}
	page = c.get("/autodelete").Body.String()
	if !strings.Contains(page, "Saved 2 titles. 2 will be deleted after their people watch") {
		t.Errorf("the save should say what happened:\n%s", page[:min(len(page), 1500)])
	}
	if !strings.Contains(page, `name="was|sonarr|5" value="true|alex,sam|3"`) || !strings.Contains(page, `name="people|sonarr|5" class="people" value="Alex, Sam"`) {
		t.Error("the saved rule should be shown back")
	}
	if p := c.get("/autodelete?on=1").Body.String(); strings.Contains(p, ">Heat<") || !strings.Contains(p, "Showing 1 to 2 of 2") {
		t.Error("only ticked titles")
	}
	// Saving the page again with nothing changed writes nothing.
	form = url.Values{"row": {"sonarr|5"}, "was|sonarr|5": {"true|alex,sam|3"}, "on|sonarr|5": {"1"}, "people|sonarr|5": {"Sam, Alex"}, "grace|sonarr|5": {"3"}}
	c.form("/autodelete/rules", form)
	if p := c.get("/autodelete").Body.String(); !strings.Contains(p, "No changes to save.") {
		t.Error("an unchanged page should say so")
	}
	// Unticking turns the rule off and keeps its people for next time.
	c.form("/autodelete/rules", url.Values{"row": {"sonarr|5"}, "was|sonarr|5": {"true|alex,sam|3"}, "people|sonarr|5": {"Alex, Sam"}, "grace|sonarr|5": {"3"}})
	if rules, _ := st.ActiveDeleteRules(ctx); len(rules) != 1 || rules[0].Title != "Jeopardy!" {
		t.Fatalf("after unticking Andor: %+v", rules)
	}
	// A title that left Sonarr is reported, not silently dropped.
	c.form("/autodelete/rules", url.Values{"row": {"sonarr|999"}, "was|sonarr|999": {"false||24"}, "on|sonarr|999": {"1"}, "people|sonarr|999": {"sam"}, "grace|sonarr|999": {"1"}})
	if p := c.get("/autodelete").Body.String(); !strings.Contains(p, "be saved because it is no longer in Sonarr or Radarr") {
		t.Error("a vanished title should be reported")
	}
}

// A rule changed in Frontarr after the page was opened isn't overwritten by
// it, and the number of newest episodes kept is on the page.
func TestAutoDeleteRulesChangedElsewhere(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	if _, err := st.SaveArrItem(ctx, store.ArrItem{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Eight of Ten Do Numbers", TVDB: 1, Data: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	st.SetDeleteKeepLast(ctx, "sonarr", 5, 4)
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"sam"}, true, 60) // from Frontarr
	stale := url.Values{"row": {"sonarr|5"}, "was|sonarr|5": {"false||60"}, "people|sonarr|5": {"alex"}, "grace|sonarr|5": {"60"}, "keep|sonarr|5": {"0"}}
	c.form("/autodelete/rules", stale)
	if r, _ := st.DeleteRuleOf(ctx, "sonarr", 5); !r.Enabled || r.KeepLast != 4 || r.Users[0] != "sam" {
		t.Fatalf("overwritten: %+v", r)
	}
	page := c.get("/autodelete?q=eight+ten+numbers").Body.String()
	for _, want := range []string{"changed somewhere else", `name="was|sonarr|5" value="true|sam|60|keep4"`, `name="keep|sonarr|5" min="0" max="500" value="4"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q", want)
		}
	}
	c.form("/autodelete/rules", url.Values{"row": {"sonarr|5"}, "was|sonarr|5": {"true|sam|60|keep4"}, "on|sonarr|5": {"1"}, "people|sonarr|5": {"sam"}, "grace|sonarr|5": {"60"}, "keep|sonarr|5": {"2"}})
	if r, _ := st.DeleteRuleOf(ctx, "sonarr", 5); !r.Enabled || r.KeepLast != 2 {
		t.Fatalf("not saved: %+v", r)
	}
}
