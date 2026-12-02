package web

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestAutoDeleteWaitForNewTitlesIsRemembered(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	for _, it := range []store.ArrItem{
		{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Andor", TVDB: 1, Data: []byte(`{}`)},
		{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", TMDB: 3, Data: []byte(`{}`)},
		{Instance: "radarr", ArrID: 8, Kind: "movie", Title: "Ronin", TMDB: 4, Data: []byte(`{}`)},
	} {
		if _, err := st.SaveArrItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	st.SaveDeleteRule(ctx, "radarr", 8, []string{"sam"}, true, 5) // its own wait, which must not change

	page := c.get("/autodelete").Body.String()
	for _, want := range []string{`name="default_grace" min="0" value="24"`, `name="grace|sonarr|5" min="0" value="24"`, `name="was|sonarr|5" value="false||24"`, "A wait of 0 hours deletes as soon as it has been watched", "> hours</td>"} {
		if !strings.Contains(page, want) {
			t.Errorf("page should contain %q", want)
		}
	}

	// Tick Andor with a wait of 0 and make 0 the wait for new titles.
	w := c.form("/autodelete/rules", url.Values{"row": {"sonarr|5", "radarr|7", "radarr|8"}, "default_people": {"sam"}, "default_grace": {"0"},
		"was|sonarr|5": {"false||24"}, "on|sonarr|5": {"1"}, "people|sonarr|5": {""}, "grace|sonarr|5": {"0"},
		"was|radarr|7": {"false||24"}, "people|radarr|7": {""}, "grace|radarr|7": {"24"},
		"was|radarr|8": {"true|sam|5"}, "on|radarr|8": {"1"}, "people|radarr|8": {"sam"}, "grace|radarr|8": {"5"}})
	if w.Code != 303 {
		t.Fatalf("save: %d", w.Code)
	}
	page = c.get("/autodelete").Body.String()
	for _, want := range []string{"Saved 1 title.", "1 with a wait of 0 goes as soon as it has been watched, then 24 hours on the waiting list",
		`name="default_grace" min="0" value="0"`, `name="grace|sonarr|5" min="0" value="0"`,
		`name="grace|radarr|7" min="0" value="0"`, `name="was|radarr|7" value="false||0"`, // no rule yet: shows the new usual wait
		`name="grace|radarr|8" min="0" value="5"`} {
		if !strings.Contains(page, want) {
			t.Errorf("after saving, page should contain %q", want)
		}
	}
	rules, _ := st.ActiveDeleteRules(ctx)
	got := map[string]int{}
	for _, r := range rules {
		got[r.Title] = r.GraceHours
	}
	if len(got) != 2 || got["Andor"] != 0 || got["Ronin"] != 5 {
		t.Fatalf("rules: %v", got)
	}

	// Saving the settings form keeps the remembered wait.
	c.form("/autodelete/settings", url.Values{"server_mode": {"all"}, "library_mode": {"all"}, "delay_hours": {"0"}, "tag": {"autodelete"}})
	page = c.get("/autodelete").Body.String()
	if !strings.Contains(page, `name="default_grace" min="0" value="0"`) || !strings.Contains(page, `name="delay_hours" min="0" value="0"`) {
		t.Error("the settings form should keep the wait for new titles, and accept 0 hours")
	}
}
