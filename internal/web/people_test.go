package web

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

var historyUser = regexp.MustCompile(`<option value="([^"]+)"[^>]*>[^<]*</option>`)

// pickerNames lists the people the History page's "whose history" menu offers.
func pickerNames(page string) string {
	i := strings.Index(page, `name="user"`)
	if i < 0 {
		return "(no picker)"
	}
	end := strings.Index(page[i:], "</select>")
	var out []string
	for _, m := range historyUser.FindAllStringSubmatch(page[i:i+end], -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, ",")
}

func TestOnlyPeopleWithAccessAreListed(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 3}}
	st.UpsertMedia(ctx, &m)
	play := func(user string, n int, daysAgo int) {
		for i := 0; i < n; i++ {
			st.RecordPlay(ctx, m.ID, user, time.Now().Add(-time.Duration(daysAgo*24+i*5)*time.Hour), "test", "", false)
		}
	}
	play("Sam", 5, 400)       // on Plex, nothing lately
	play("Riley", 4, 2)       // not on Plex, but watching now (another app)
	play("OldFriend", 3, 900) // legacy: no access, nothing lately
	play("Cousin", 2, 800)    // legacy too
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", TMDB: 3, Data: []byte(`{}`)})

	// Until Plex has said who has access, nobody is hidden.
	if got := pickerNames(c.get("/history").Body.String()); got != "Sam,Riley,OldFriend,Cousin" {
		t.Fatalf("before Plex answers: %s", got)
	}
	// Plex shares the server with Sam and with Newbie, who hasn't watched anything.
	st.SetKV(ctx, "people|plex", fmt.Sprintf(`{"names":["sam","Newbie"],"at":%d}`, time.Now().Unix()))
	if got := pickerNames(c.get("/history").Body.String()); got != "Sam,Riley" {
		t.Fatalf("automatic: %s", got)
	}
	// A hidden person's history is still there when asked for by name.
	if p := c.get("/history?user=OldFriend").Body.String(); strings.Count(p, "Heat") < 3 {
		t.Error("hiding a person must not hide their history")
	}
	page := c.get("/settings").Body.String()
	for _, want := range []string{`id="people"`, "2 hidden", "Hidden: no Plex access now, and nothing watched lately", "Shown: has Plex access now", "Shown: watched something lately", "Newbie"} {
		if !strings.Contains(page, want) {
			t.Errorf("settings should contain %q", want)
		}
	}
	// Rules about who must watch offer people with access, even with no plays.
	if p := c.get("/autodelete").Body.String(); !strings.Contains(p, `value="Newbie"`) || strings.Contains(p, `value="OldFriend"`) {
		t.Error("the people chooser should offer Newbie and not OldFriend")
	}

	// Pin Cousin on, hide Riley, and stop counting recent plays.
	w := c.form("/settings/people", url.Values{"recent_days": {"0"},
		"name": {"Sam", "Riley", "OldFriend", "Cousin", "Newbie"}, "choice": {"auto", "hide", "auto", "show", "auto"}})
	if w.Code != 303 || w.Header().Get("Location") != "/settings#people" {
		t.Fatalf("save: %d %s", w.Code, w.Header().Get("Location"))
	}
	if got := pickerNames(c.get("/history").Body.String()); got != "Sam,Cousin" {
		t.Fatalf("with choices: %s", got)
	}
	page = c.get("/settings").Body.String()
	for _, want := range []string{"Hidden: you chose to hide them", "Shown: you chose to show them", `name="recent_days" min="0" value="0"`} {
		if !strings.Contains(page, want) {
			t.Errorf("after saving, settings should contain %q", want)
		}
	}
	// Show everyone brings the legacy names back, except the one hidden by hand.
	c.form("/settings/people", url.Values{"recent_days": {"90"}, "show_everyone": {"1"},
		"name": {"Sam", "Riley", "OldFriend", "Cousin"}, "choice": {"auto", "hide", "auto", "auto"}})
	if got := pickerNames(c.get("/history").Body.String()); got != "Sam,OldFriend,Cousin" {
		t.Fatalf("show everyone: %s", got)
	}
	var plays int
	st.DB.QueryRow(`SELECT COUNT(*) FROM plays`).Scan(&plays)
	if plays != 14 {
		t.Fatalf("no history may be touched: %d plays", plays)
	}
}
