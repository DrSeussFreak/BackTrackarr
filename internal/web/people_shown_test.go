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

// The name chosen on Settings, People is what people see: on the Library
// page's playlist owners and in what the apps are sent. The person's own
// name is still what forms send back.
func TestChosenNameIsShownNotTheAccountName(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	t.Cleanup(func() { setDisplayNames(nil) })
	c := newClient(t, h, "10.0.0.8")
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 3}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "kid.account", time.Now().Add(-2*time.Hour), "test", "", false)
	if _, err := st.SaveList(ctx, &store.PlexList{ServerID: "srv", Kind: "playlist", Owner: "kid.account", RatingKey: "500", Title: "Heist night",
		Items: []store.ListItem{{Title: "Heat", Type: "movie"}}}); err != nil {
		t.Fatal(err)
	}
	if w := c.form("/settings/people", url.Values{"recent_days": {"90"}, "name": {"kid.account"}, "choice": {"auto"}, "alias": {"Emma"}}); w.Code != 303 {
		t.Fatalf("save: %d", w.Code)
	}

	lib := c.get("/library").Body.String()
	if !strings.Contains(lib, "<td>Emma</td>") {
		t.Error("the Library page should show the playlist owner's chosen name")
	}
	if strings.Contains(lib, "kid.account") {
		t.Error("the Library page still shows the account name")
	}

	// The apps get every chosen name, to show them for anyone.
	me := c.get("/api/me").Body.String()
	for _, want := range []string{`"names":[{"name":"kid.account","display":"Emma"}]`, `"name":"kid.account","display":"Emma","plays":1`} {
		if !strings.Contains(me, want) {
			t.Errorf("/api/me should contain %s, got %s", want, me)
		}
	}

}
