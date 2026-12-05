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

func TestPeopleCanBeGivenANameToShow(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	t.Cleanup(func() { setDisplayNames(nil) })
	c := newClient(t, h, "10.0.0.7")
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 3}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "xX_plexguy_77", time.Now().Add(-2*time.Hour), "test", "", false)
	st.RecordPlay(ctx, m.ID, "kid.account", time.Now().Add(-30*time.Hour), "test", "", false)
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", TMDB: 3, Data: []byte(`{}`)})
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"kid.account"}, true, 0)

	save := func(aliases ...string) string {
		t.Helper()
		w := c.form("/settings/people", url.Values{"recent_days": {"90"},
			"name": {"xX_plexguy_77", "kid.account"}, "choice": {"auto", "auto"}, "alias": aliases})
		if w.Code != 303 {
			t.Fatalf("save: %d", w.Code)
		}
		return c.get("/settings").Body.String()
	}
	page := save("  Dad ", "Emma")
	for _, want := range []string{"2 people are shown", `name="alias" value="Dad"`, `name="alias" value="Emma"`, "<b>xX_plexguy_77</b>"} {
		if !strings.Contains(page, want) {
			t.Errorf("settings should contain %q", want)
		}
	}
	// The name shows; what is sent back is still the person's own name.
	hist := c.get("/history").Body.String()
	for _, want := range []string{`<option value="xX_plexguy_77" >Dad</option>`, `<option value="kid.account" >Emma</option>`, ">Dad</a></td>", ">Emma</a></td>"} {
		if !strings.Contains(hist, want) {
			t.Errorf("history should contain %q", want)
		}
	}
	if strings.Contains(hist, ">kid.account</a></td>") {
		t.Error("history still shows the account name")
	}
	if p := c.get("/history?user=kid.account").Body.String(); !strings.Contains(p, ">Emma</a></td>") || strings.Contains(p, ">Dad</a></td>") {
		t.Error("filtering still works by the person's own name")
	}
	if p := c.get("/").Body.String(); !strings.Contains(p, ">Dad (1)</option>") {
		t.Error("the dashboard picker should show the chosen name")
	}
	ad := c.get("/autodelete").Body.String()
	for _, want := range []string{`value="kid.account" data-label="Emma"> Emma</label>`, `name="people|radarr|7" class="people" value="kid.account"`, ">Emma must watch</option>"} {
		if !strings.Contains(ad, want) {
			t.Errorf("auto-delete should contain %q", want)
		}
	}
	// Rules still name the real account.
	if rules, _ := st.ActiveDeleteRules(ctx); len(rules) != 1 || rules[0].Users[0] != "kid.account" {
		t.Fatalf("rules must keep the real name: %+v", rules)
	}

	// Two people can't look the same, and nobody can take another's own name.
	if p := save("Emma", "Emma"); !strings.Contains(p, "two people would both be shown as") || !strings.Contains(p, `name="alias" value="Dad"`) {
		t.Error("a duplicate name should be refused and nothing changed")
	}
	if p := save("kid.account", "Emma"); !strings.Contains(p, "is another person&#39;s own name") {
		t.Error("another person's own name should be refused")
	}
	// Blank goes back to their own name.
	if p := save("", "Emma"); strings.Contains(p, `value="Dad"`) {
		t.Error("a blank name should clear it")
	}
	if p := c.get("/history").Body.String(); !strings.Contains(p, ">xX_plexguy_77</a></td>") || !strings.Contains(p, ">Emma</a></td>") {
		t.Error("cleared name should show the account name again")
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM plays WHERE user IN ('xX_plexguy_77','kid.account')`).Scan(&n)
	if n != 2 {
		t.Fatalf("plays must keep the real names: %d", n)
	}
}
