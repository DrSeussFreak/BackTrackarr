package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The Upgrades panel saves, Send to Sonarr and Radarr writes the formats,
// and a Search for releases button reaches Sonarr and comes back.
func TestUpgradesPanelAndSearchButton(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	arr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+string(b))
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/customformat":
			io.WriteString(w, `[]`)
		case "POST /api/v3/customformat":
			var in map[string]any
			json.Unmarshal(b, &in)
			in["id"] = len(calls)
			json.NewEncoder(w).Encode(in)
		case "GET /api/v3/qualityprofile":
			io.WriteString(w, `[{"id":1,"name":"HD","formatItems":[]}]`)
		case "GET /api/v3/series":
			io.WriteString(w, `[{"id":7,"title":"Animal Control","year":2023}]`)
		}
	}))
	defer arr.Close()
	cfg := &config.Config{WebhookToken: "hook", Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: arr.URL, APIKey: "k"}}}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")

	if page := c.get("/settings").Body.String(); !strings.Contains(page, `value="PSA, NeoNoir, Ivy"`) || !strings.Contains(page, "Send to Sonarr and Radarr") {
		i := strings.Index(page, "upgrades")
		if i < 0 {
			i = 0
		}
		t.Fatal("Upgrades panel missing:", len(page), page[i:min(len(page), i+600)])
	}
	if w := c.form("/settings/upgrades", url.Values{"groups": {"PSA, NeoNoir,Ivy"}, "on": {"1"}}); w.Code != 303 {
		t.Fatal(w.Code)
	}
	if s := eng.UpgradeSettings(context.Background()); !s.On || len(s.Groups) != 3 || s.Groups[1] != "NeoNoir" {
		t.Fatalf("%+v", s)
	}
	if w := c.form("/settings/upgrades/apply", url.Values{}); w.Code != 303 {
		t.Fatal(w.Code)
	}
	w := c.form("/arr/search", url.Values{"kind": {"show"}, "title": {"Animal Control"}, "season": {"5"}, "back": {"https://evil.example.com/"}})
	if w.Code != 303 || strings.Contains(w.Header().Get("Location"), "evil") {
		t.Fatalf("search: %d %s", w.Code, w.Header().Get("Location"))
	}
	mu.Lock()
	all := strings.Join(calls, "\n")
	mu.Unlock()
	for _, want := range []string{"POST /api/v3/customformat", "BackTrackarr: PSA", "PUT /api/v3/qualityprofile/1", `"SeasonSearch"`} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
}
