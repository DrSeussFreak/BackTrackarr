package web

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestPlaylistBackupPages(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.9")
	ctx := context.Background()
	l := &store.PlexList{ServerID: "srv", Kind: "playlist", Owner: "alice", RatingKey: "500", Title: "Heist night",
		Smart: true, Content: "library://x/directory/y", Data: []byte(`{"title":"Heist night","smart":true,"content":"library://x/directory/y"}`),
		Items: []store.ListItem{{Title: "Heat (1995)", Type: "movie"}, {Title: "Ronin (1998)", Type: "movie"}}}
	if _, err := st.SaveList(ctx, l); err != nil {
		t.Fatal(err)
	}
	l2 := *l
	l2.Title, l2.Data, l2.Items = "Heists", []byte(`{"title":"Heists","smart":false}`), l.Items[:1]
	if _, err := st.SaveList(ctx, &l2); err != nil {
		t.Fatal(err)
	}

	page := c.get(fmt.Sprintf("/library/lists/%d", l2.ID))
	if page.Code != 200 || !strings.Contains(page.Body.String(), "Earlier versions") || !strings.Contains(page.Body.String(), "1 earlier version kept") {
		t.Fatalf("list page should list the earlier version: %d", page.Code)
	}
	var at int64
	if vs, _ := st.ItemVersions(ctx, "playlist", l2.ID); len(vs) == 1 {
		at = vs[0].CapturedAt
	}
	old := c.get(fmt.Sprintf("/library/lists/%d?v=%d", l2.ID, at)).Body.String()
	if !strings.Contains(old, "Ronin") || !strings.Contains(old, `name="version"`) || !strings.Contains(old, "Smart filter then") {
		t.Fatal("opening an earlier version should show its items and copy that version")
	}
	if w := c.get("/library/restore"); w.Code != 200 || !strings.Contains(w.Body.String(), "Download playlists backup") {
		t.Fatalf("restore page: %d", w.Code)
	}
	w := c.get("/library/playlists/backup")
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), "backtrackarr-playlists-") {
		t.Fatalf("backup download: %d %s", w.Code, w.Header().Get("Content-Disposition"))
	}
	var b struct {
		Format    string
		Playlists []struct {
			Title    string
			Versions []struct{ Smart bool }
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil || b.Format != "backtrackarr-playlists" || len(b.Playlists) != 1 ||
		len(b.Playlists[0].Versions) != 1 || !b.Playlists[0].Versions[0].Smart {
		t.Fatalf("backup file wrong: %v %+v", err, b)
	}
	// The apps read the list's id to open it.
	lib := c.do("GET", "/library", nil, map[string]string{"Accept": "application/json"}).Body.String()
	if !strings.Contains(lib, fmt.Sprintf(`"id":%d`, l2.ID)) {
		t.Fatal("the library JSON should carry each list's id")
	}
}
