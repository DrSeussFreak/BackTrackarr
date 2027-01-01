package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Books says so while its totals are worked out, and shows them once there.
func TestBooksPageWithoutTotals(t *testing.T) {
	open, _ := newTestServer(t, "")
	c := newClient(t, open, "10.0.0.9")
	if b := c.get("/books").Body.String(); strings.Contains(b, "Working out the totals") || !strings.Contains(b, "Finished this year") {
		t.Error("a small shelf has its totals at once")
	}
	if b := c.do("GET", "/books", nil, map[string]string{"Accept": "application/json"}).Body.String(); !strings.Contains(b, `"Stats":{`) {
		t.Errorf("the apps get %.200s", b)
	}

	s, _, _ := newPermServer(t)
	page := func(stats *store.ShelfStats, updating bool) string {
		w := httptest.NewRecorder()
		s.render(w, "shelf", M{"Title": "Books", "Nav": "books", "Path": "/books", "IsGames": false, "Type": "", "Stats": stats, "Q": store.ShelfQuery{},
			"Updating": updating, "Refresh": stats == nil})
		return w.Body.String()
	}
	if b := page(nil, true); !strings.Contains(b, "Working out the totals") || !strings.Contains(b, "bt-refresh") || strings.Contains(b, "Finished this year") || strings.Contains(b, "worked out again") || !strings.Contains(b, "</html>") {
		t.Errorf("with no totals yet: %s", b)
	}
	if b := page(&store.ShelfStats{Titles: 1234}, true); !strings.Contains(b, "1,234") || !strings.Contains(b, "worked out again") || strings.Contains(b, "bt-refresh") {
		t.Error("the last totals show, and say they are being worked out again")
	}
	if b := page(&store.ShelfStats{Titles: 1234}, false); strings.Contains(b, "worked out again") {
		t.Error("says it is busy when it isn't")
	}
}
