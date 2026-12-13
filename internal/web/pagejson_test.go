package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The apps read every main page as JSON, and no setting, key or webhook
// address ever comes with it.
func TestPagesAnswerAppsInJSON(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook-secret-token", SessionTTL: time.Hour, WatchedPercent: 80,
		TMDBKey: "", SeerrKey: "seerr-secret-key",
		Arr: []config.ArrInstance{{Kind: "radarr", Name: "radarr", URL: "http://radarr.example.com", APIKey: "radarr-secret-key"}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	h := New(cfg, st, eng, log).Handler()
	ctx := context.Background()
	m := model.Media{Kind: model.Episode, Title: "Pilot", ShowTitle: "Best Medicine", Season: 1, Episode: 1}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, m.ID, "sam", time.Now().Add(-time.Hour), "test", "", false)
	c := newClient(t, h, "10.0.4.11")
	get := func(path string) (int, string) {
		w := c.do("GET", path, nil, map[string]string{"Accept": "application/json"})
		return w.Code, w.Body.String()
	}
	for path, want := range map[string]string{
		"/watchlist": "watchlist", "/calendar": "calendar", "/year/2026": "year", "/search?q=pilot": "search",
		"/streaming": "streaming", "/library": "library", "/comics": "comics", "/books": "shelf", "/games": "shelf",
		"/recs": "recs", "/show?t=Best+Medicine&user=sam": "show", "/show?t=Best+Medicine&s=1&user=sam": "show",
		"/title/" + strconv.FormatInt(m.ID, 10) + "?user=sam": "title",
	} {
		code, body := get(path)
		var out map[string]any
		if code != 200 || json.Unmarshal([]byte(body), &out) != nil || out["page"] != want {
			t.Errorf("%s: %d %.300s", path, code, body)
			continue
		}
		for _, secret := range []string{"secret", "APIKey", "Cfg", "WebhookToken", "hook-", `"Flash":`, `"Arr":`, "Token"} {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaks %q", path, secret)
			}
		}
	}
	if code, body := get("/show?t=Best+Medicine&s=1&user=sam"); !strings.Contains(body, `"Episodes"`) {
		t.Errorf("a season should list its episodes: %d %.300s", code, body)
	}
	// A page with no app view of its own comes as blocks, and the browser still gets HTML.
	if code, body := get("/settings"); code != 200 || !strings.Contains(body, `"Blocks"`) {
		t.Errorf("settings: %d %.200s", code, body)
	}
	if w := c.get("/watchlist"); !strings.Contains(w.Body.String(), "<html") {
		t.Error("the website should still get its page")
	}
}
