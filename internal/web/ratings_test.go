package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestRatingsOnPages(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.4")
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	st.UpsertMedia(ctx, &m)
	st.SetRatingFrom(ctx, m.ID, "sam", 9, time.Unix(1700000000, 0), "trakt-import")
	if body := c.get(fmt.Sprintf("/title/%d", m.ID)).Body.String(); !strings.Contains(body, ", from Trakt") {
		t.Errorf("the title page should say where the rating came from:\n%s", body)
	}
	sync := c.get("/sync").Body.String()
	if !strings.Contains(sync, "A rating you give here goes to Plex at once") || !strings.Contains(sync, `href="/ratings/fill"`) {
		t.Error("the sync page should have the ratings section")
	}
	// Without Plex there is nothing to check, and it says so.
	w := c.get("/ratings/fill")
	if w.Code != 303 || w.Header().Get("Location") != "/sync" {
		t.Fatalf("fill without Plex: %d %s", w.Code, w.Header().Get("Location"))
	}
	if body := c.get("/sync").Body.String(); !strings.Contains(body, "Plex isn&#39;t connected") && !strings.Contains(body, "Plex isn't connected") {
		t.Error("it should explain that Plex isn't connected")
	}
	for src, want := range map[string]string{"plex-sync": "Plex", "plex-webhook": "Plex", "simkl-import": "Simkl", "": "", "letterboxd": "letterboxd"} {
		if got := ratedFrom(src); got != want {
			t.Errorf("ratedFrom(%q) = %q, want %q", src, got, want)
		}
	}
}
