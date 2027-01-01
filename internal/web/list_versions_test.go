package web

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A list's page shows the newest earlier versions; the rest are a click away,
// and a link to an old one still opens it.
func TestListPageShowsNewestVersions(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.9")
	var id int64
	// save stores the list as it is at step i, which keeps step i-1 as a copy
	// from the time 999+i.
	save := func(i int) {
		t.Helper()
		name := fmt.Sprintf("Film %03d", i)
		if _, err := st.SaveList(context.Background(), &store.PlexList{ServerID: "srv", Kind: "playlist", Owner: "alice", RatingKey: "500", Title: name,
			Data: []byte(`{"title":"` + name + `"}`), Items: []store.ListItem{{Title: name, Type: "movie"}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec(`UPDATE plex_versions SET captured_at=? WHERE captured_at>1000000`, 999+i); err != nil {
			t.Fatal(err)
		}
		if err := st.DB.QueryRow(`SELECT id FROM plex_lists`).Scan(&id); err != nil {
			t.Fatal(err)
		}
	}
	add := func(from, to int) {
		t.Helper()
		for i := from; i <= to; i++ {
			save(i + 1)
		}
	}
	save(1)
	url := fmt.Sprintf("/library/lists/%d", id)
	rows := func(b string) int { return strings.Count(b, `#versions">Open</a>`) }

	add(1, versionsShown)
	if b := c.get(url).Body.String(); rows(b) != versionsShown || strings.Contains(b, "Show all") {
		t.Errorf("%d rows with exactly %d versions", rows(b), versionsShown)
	}
	add(versionsShown+1, 25)
	b := c.get(url).Body.String()
	if rows(b) != versionsShown || !strings.Contains(b, "Show all 25") || !strings.Contains(b, "25 earlier versions kept") {
		t.Errorf("%d rows, and the page should say 25 are kept", rows(b))
	}
	if !strings.Contains(b, "?v=1025#") || strings.Contains(b, "?v=1001#") {
		t.Error("not the newest ones")
	}
	if b := c.get(url + "?all=1").Body.String(); rows(b) != 25 || strings.Contains(b, "Show all") {
		t.Errorf("all=1 shows %d", rows(b))
	}
	if b := c.get(url + "?v=1001").Body.String(); rows(b) != 25 || !strings.Contains(b, `name="version"`) {
		t.Errorf("a link to an old version shows %d rows", rows(b))
	}
	if b := c.get(url + "?v=5").Body.String(); strings.Contains(b, `name="version"`) {
		t.Error("a version that isn't there opened something")
	}
}
