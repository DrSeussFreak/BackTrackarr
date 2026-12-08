package web

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func TestWatchlistShowsAPageAtATime(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80}
	_, c := addressServer(t, cfg)
	for i := 0; i < 230; i++ {
		if w := c.form("/watchlist/add", url.Values{"kind": {"movie"}, "title": {fmt.Sprintf("Film %03d", i)}}); w.Code != 303 {
			t.Fatalf("add %d: %d", i, w.Code)
		}
	}
	body := c.get("/watchlist").Body.String()
	if n := strings.Count(body, `class="poster-card`); n != watchPageSize {
		t.Fatalf("first page shows %d titles, want %d", n, watchPageSize)
	}
	if !strings.Contains(body, "Page 1 of 3") || !strings.Contains(body, "page=2") || strings.Contains(body, "page=0") {
		t.Fatal("first page should link to page 2 only")
	}
	if !strings.Contains(body, "All <small>230</small>") {
		t.Fatal("counts should cover every title, not just this page")
	}
	last := c.get("/watchlist?page=3").Body.String()
	if n := strings.Count(last, `class="poster-card`); n != 30 || !strings.Contains(last, "Film 000") {
		t.Fatalf("last page shows %d titles", n)
	}
	if far := c.get("/watchlist?page=99").Body.String(); !strings.Contains(far, "Page 3 of 3") {
		t.Fatal("a page past the end should show the last page")
	}
}
