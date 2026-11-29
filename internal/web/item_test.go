package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestComicAndBookPages(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.6")
	comic := store.Comic{ExtKey: "k1", Series: "Saga", Issue: "7", Publisher: "Image", ReleaseDate: "2012-11-14", Raw: map[string]string{}}
	if _, err := st.UpsertComic(ctx, &comic); err != nil {
		t.Fatal(err)
	}
	var id int64
	st.DB.QueryRow(`SELECT id FROM comics WHERE ext_key='k1'`).Scan(&id)
	st.AddComicRead(ctx, id, time.Unix(1700000000, 0), "clz")
	list := c.get("/comics").Body.String()
	if !strings.Contains(list, fmt.Sprintf(`href="/comics/%d"`, id)) {
		t.Error("the comics list should link each comic")
	}
	page := c.get(fmt.Sprintf("/comics/%d", id)).Body.String()
	for _, want := range []string{"Saga #7", "Image", "2012-11-14", "Each time it was read", "Add a free Comic Vine key"} {
		if !strings.Contains(page, want) {
			t.Errorf("comic page should contain %q", want)
		}
	}
	if w := c.get("/comics/99999"); w.Code != 404 {
		t.Errorf("unknown comic: %d", w.Code)
	}

	book := store.ShelfItem{MediaType: "game", Source: "steam", ExtKey: "g1", Title: "Portal", Platform: "PC", Year: 2007}
	if _, err := st.UpsertShelfItem(ctx, &book); err != nil {
		t.Fatal(err)
	}
	bid, _ := st.ShelfItemID(ctx, "steam", "g1")
	item := c.get(fmt.Sprintf("/item/%d", bid)).Body.String()
	for _, want := range []string{"Portal", "PC", "2007", "Back to Games"} {
		if !strings.Contains(item, want) {
			t.Errorf("item page should contain %q", want)
		}
	}
	if !strings.Contains(c.get("/games").Body.String(), fmt.Sprintf(`href="/item/%d"`, bid)) {
		t.Error("the games list should link each game")
	}
	if w := c.get("/item/99999"); w.Code != 404 {
		t.Errorf("unknown item: %d", w.Code)
	}
}
