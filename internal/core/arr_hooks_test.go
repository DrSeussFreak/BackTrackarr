package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// hookArr is a small Sonarr or Radarr: a library, and its Connect list.
type hookArr struct {
	mu       sync.Mutex
	kind     string // series | movie
	items    map[string]map[string]any
	hooks    []map[string]any
	reads    map[string]int
	refuse   bool // the webhook test fails, as when the address is wrong
	writes   []string
	nextHook int
}

func (f *hookArr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, "/api/v3")
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/"+f.kind+"/"):
		id := strings.TrimPrefix(p, "/"+f.kind+"/")
		f.reads[id]++
		it, ok := f.items[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(it)
	case r.Method == http.MethodGet && p == "/notification":
		json.NewEncoder(w).Encode(f.hooks)
	case r.Method == http.MethodGet && p == "/notification/schema":
		json.NewEncoder(w).Encode([]map[string]any{
			{"implementation": "Email", "fields": []any{}},
			{"implementation": "Webhook", "id": 0, "name": "", "presets": []any{}, "supportsOnGrab": true, "onGrab": false,
				"supportsOnDownload": true, "onDownload": false, "supportsOnRename": true, "onRename": false,
				"supportsOnSeriesDelete": f.kind == "series", "onSeriesDelete": false, "supportsOnMovieDelete": f.kind == "movie", "onMovieDelete": false,
				"fields": []any{map[string]any{"name": "url"}, map[string]any{"name": "method", "value": 2}}},
		})
	case (r.Method == http.MethodPost && p == "/notification") || (r.Method == http.MethodPut && strings.HasPrefix(p, "/notification/")):
		f.writes = append(f.writes, r.Method+" "+p)
		if f.refuse {
			http.Error(w, `[{"propertyName":"Url","errorMessage":"Unable to post to webhook"}]`, http.StatusBadRequest)
			return
		}
		var n map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &n)
		if r.Method == http.MethodPost {
			f.nextHook++
			n["id"] = f.nextHook
			f.hooks = append(f.hooks, n)
		} else {
			for i, h := range f.hooks {
				if strings.HasSuffix(p, "/"+jsonNum(h["id"])) {
					f.hooks[i] = n
				}
			}
		}
		json.NewEncoder(w).Encode(n)
	default:
		http.NotFound(w, r)
	}
}

func jsonNum(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func hookEngine(t *testing.T, kind string) (*Engine, *hookArr) {
	t.Helper()
	old := arrHookWait
	arrHookWait = 20 * time.Millisecond
	t.Cleanup(func() { arrHookWait = old })
	f := &hookArr{kind: "series", items: map[string]map[string]any{}, reads: map[string]int{}}
	if kind == "radarr" {
		f.kind = "movie"
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := &config.Config{WebhookToken: "hook", Arr: []config.ArrInstance{{Kind: kind, Name: kind, URL: srv.URL, APIKey: "k"}}}
	eng, _, _ := testEngine(t, newFakePlex("srvA"), cfg)
	return eng, f
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestArrWebhookUpdatesOneTitleAtOnce(t *testing.T) {
	eng, f := hookEngine(t, "sonarr")
	// Five events must land inside one wait to be one read. 20ms (the
	// other hook tests) is too tight on a slow, busy CI runner with -race.
	arrHookWait = 300 * time.Millisecond
	ctx := context.Background()
	have := func() []string {
		in, err := eng.st.InArr(ctx, 0, 555, "")
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	f.items["7"] = map[string]any{"id": 7, "title": "Severance", "year": 2022, "tvdbId": 555, "monitored": true, "path": "/tv/Severance"}

	// A season import sends one event per episode: one read covers them all.
	for i := 0; i < 5; i++ {
		if _, err := eng.ArrEvent(ctx, "sonarr", []byte(`{"eventType":"Download","series":{"id":7,"title":"Severance"}}`)); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the show to be archived", func() bool { return len(have()) == 1 })
	f.mu.Lock()
	reads := f.reads["7"]
	f.mu.Unlock()
	if reads != 1 {
		t.Fatalf("five events for one show should be one read, got %d", reads)
	}

	// Test, grab and health events change nothing and read nothing.
	for _, body := range []string{`{"eventType":"Test","series":{"id":1}}`, `{"eventType":"Grab","series":{"id":7}}`, `{"eventType":"Health"}`} {
		if _, err := eng.ArrEvent(ctx, "sonarr", []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(arrHookWait + 100*time.Millisecond) // a read, if any, would be done by now
	f.mu.Lock()
	if f.reads["7"] != 1 || f.reads["1"] != 0 {
		t.Fatalf("test and grab events must not read: %v", f.reads)
	}
	f.mu.Unlock()

	// Deleting the show takes it out of the "already have it" filter.
	if _, err := eng.ArrEvent(ctx, "sonarr", []byte(`{"eventType":"SeriesDelete","series":{"id":7}}`)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the show to be marked gone", func() bool { return len(have()) == 0 })

	// A title the instance no longer has is marked gone as well.
	f.items["8"] = map[string]any{"id": 8, "title": "Andor", "tvdbId": 556}
	eng.ArrEvent(ctx, "sonarr", []byte(`{"eventType":"SeriesAdd","series":{"id":8}}`))
	waitFor(t, "the second show", func() bool { in, _ := eng.st.InArr(ctx, 0, 556, ""); return len(in) == 1 })
	f.mu.Lock()
	delete(f.items, "8")
	f.mu.Unlock()
	eng.ArrEvent(ctx, "sonarr", []byte(`{"eventType":"Rename","series":{"id":8}}`))
	waitFor(t, "the missing show to be marked gone", func() bool { in, _ := eng.st.InArr(ctx, 0, 556, ""); return len(in) == 0 })

	if _, err := eng.ArrEvent(ctx, "nope", []byte(`{}`)); err == nil {
		t.Fatal("an unknown instance must be refused")
	}
	if _, err := eng.ArrEvent(ctx, "sonarr", []byte(`not json`)); err == nil {
		t.Fatal("a body that isn't JSON must be refused")
	}
}

func TestArrWebhookIsAddedAndKeptCurrent(t *testing.T) {
	eng, f := hookEngine(t, "radarr")
	ctx := context.Background()
	state := func(base string) string { return eng.ArrHooks(ctx, base)[0].State }
	if got := state("http://bt:8787"); got != "off" {
		t.Fatalf("no webhook yet: %q", got)
	}
	if err := eng.SetArrHook(ctx, "radarr", "http://bt:8787"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	h := f.hooks[0]
	f.mu.Unlock()
	if h["name"] != "BackTrackarr" || hookField(h, "url") != "http://bt:8787/webhook/arr/radarr/hook" {
		t.Fatalf("webhook saved wrong: %v", h)
	}
	if h["onDownload"] != true || h["onRename"] != true || h["onMovieDelete"] != true {
		t.Fatalf("library events should be on: %v", h)
	}
	// Everything the app supports is on, grabs included, so its events can
	// be announced; what it doesn't support stays off.
	if h["onGrab"] != true || h["onSeriesDelete"] == true {
		t.Fatalf("supported events on, unsupported off: %v", h)
	}
	if _, has := h["presets"]; has {
		t.Fatal("presets must not be sent back")
	}
	if got := state("http://bt:8787"); got != "on" {
		t.Fatalf("after adding: %q", got)
	}
	// The private address changed: it shows as out of date, and one click fixes it in place.
	if got := state("http://new:8787"); got != "moved" {
		t.Fatalf("after an address change: %q", got)
	}
	if err := eng.SetArrHook(ctx, "radarr", "http://new:8787"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	if len(f.hooks) != 1 || f.writes[len(f.writes)-1] != "PUT /notification/1" {
		t.Fatalf("an existing webhook is updated, not duplicated: %v %v", len(f.hooks), f.writes)
	}
	f.refuse = true
	f.mu.Unlock()
	if got := state("http://new:8787"); got != "on" {
		t.Fatalf("after updating: %q", got)
	}
	// The app tests the address before saving. A failure is explained without the token.
	err := eng.SetArrHook(ctx, "radarr", "http://wrong:1")
	if err == nil || strings.Contains(err.Error(), "hook") || !strings.Contains(err.Error(), "http://wrong:1") {
		t.Fatalf("want a plain error naming the address and no token, got %v", err)
	}
}
