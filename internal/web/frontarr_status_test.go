package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func resetFrontarrLink() {
	l := &frontarrLinkState
	l.Lock()
	l.last, l.heard, l.saved, l.loaded, l.misses, l.since = frontarrLink{}, 0, 0, false, 0, 0
	l.Unlock()
}

// The Health page and the status Frontarr reads say how the link is doing;
// an alert comes after three checks without an answer and goes by itself.
func TestFrontarrLinkOnHealth(t *testing.T) {
	resetPairing()
	resetFrontarrLink()
	t.Cleanup(resetPairing)
	t.Cleanup(resetFrontarrLink)
	var down, noPlex atomic.Bool
	fr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "gone", 502)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fr_back" {
			http.Error(w, "no", 401)
			return
		}
		switch r.URL.Path {
		case "/api/me":
			io.WriteString(w, `{"signedIn":true,"name":"Owner","server":"Attic"}`)
		case "/api/activity":
			if noPlex.Load() {
				io.WriteString(w, `{"streams":[],"problem":"Plex didn't say what's playing."}`)
				return
			}
			io.WriteString(w, `{"streams":[{"Title":"Heat"},{"Title":"Ronin"}]}`)
		}
	}))
	defer fr.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: 24 * time.Hour, WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	srv := New(cfg, st, eng, log)
	h := srv.Handler()
	c := newClient(t, h, "10.0.0.3")
	ctx := context.Background()

	// (Another test may have left an address in the shared settings.)
	if b := c.get("/health").Body.String(); srv.frontarrAddr() == "" && strings.Contains(b, `id="frontarr"`) {
		t.Fatal("Frontarr is on Health before it's paired")
	}
	resetFrontarrLink()

	body := `{"name":"Frontarr","url":"` + fr.URL + `","code":"123456","secret":"` + strings.Repeat("s", 40) + `","key":"fr_back"}`
	w := c.do("POST", "/pair/frontarr", strings.NewReader(body), nil)
	id := strings.Split(strings.Split(w.Body.String(), `"id":"`)[1], `"`)[0]
	c.do("POST", "/frontarr/pair/"+id+"/allow", nil, nil)
	var got struct{ Token string }
	json.Unmarshal(c.do("GET", "/pair/frontarr/"+id, nil, map[string]string{"X-Pair-Secret": strings.Repeat("s", 40)}).Body.Bytes(), &got)

	b := c.get("/health").Body.String()
	for _, want := range []string{`id="frontarr"`, "Connected.", "home address", "<b>Attic</b>", "2 streams", "Not since it was paired", fr.URL} {
		if !strings.Contains(b, want) {
			t.Errorf("Health doesn't say %q", want)
		}
	}

	// Frontarr calls with its key: that is "last called here".
	var link frontarrLink
	w = c.do("GET", "/api/frontarr/status", nil, map[string]string{"Authorization": "Bearer " + got.Token})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &link) != nil || !link.Paired || !link.Reaches || link.Using != "home" || link.Playing != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	if link = srv.frontarrLinkNow(ctx, false); link.Heard == 0 {
		t.Error("Frontarr's call wasn't noted")
	}
	// A person looking at the same address in a browser isn't Frontarr calling.
	frontarrLinkState.Lock()
	frontarrLinkState.heard = 1
	frontarrLinkState.Unlock()
	c.get("/api/frontarr/status")
	if link = srv.frontarrLinkNow(ctx, false); link.Heard != 1 {
		t.Error("a browser counted as Frontarr calling")
	}

	// Frontarr answers but Plex doesn't: that is said, not "Nothing".
	noPlex.Store(true)
	srv.frontarrLinkNow(ctx, true)
	if b := c.get("/health").Body.String(); !strings.Contains(b, "Not known.") || !strings.Contains(b, "say what&#39;s playing") {
		t.Error("Health doesn't say Plex didn't answer Frontarr")
	}
	noPlex.Store(false)

	// Gone: no alert at once, one after three checks, and it clears by itself.
	down.Store(true)
	for i := 1; i <= frontarrMisses; i++ {
		if a := strings.Join(eng.Alerts(ctx), "\n"); strings.Contains(a, "Frontarr") {
			t.Fatalf("alert after only %d checks", i-1)
		}
		srv.frontarrWatch(ctx)
	}
	if a := strings.Join(eng.Alerts(ctx), "\n"); !strings.Contains(a, "Frontarr hasn't answered since") {
		t.Fatal("no alert after three checks:", a)
	}
	if b := c.get("/health").Body.String(); !strings.Contains(b, "Not answering.") || !strings.Contains(b, "Frontarr answered HTTP 502") {
		t.Error("Health doesn't say Frontarr is gone")
	}
	down.Store(false)
	srv.frontarrWatch(ctx)
	if a := strings.Join(eng.Alerts(ctx), "\n"); strings.Contains(a, "Frontarr") {
		t.Error("the alert stayed after Frontarr came back:", a)
	}
	if link = srv.frontarrLinkNow(ctx, false); !link.Reaches || link.Since != 0 {
		t.Error("still counted as gone:", link)
	}

	// Play in Frontarr by Plex's key, from a title page or Now playing.
	if w := c.get("/frontarr/play?key=4711"); w.Code != 302 || w.Header().Get("Location") != fr.URL+"/#/title/4711" {
		t.Error("play by key:", w.Code, w.Header().Get("Location"))
	}
	if w := c.get("/frontarr/play?key=4711%2F..%2Fx"); w.Code != 400 {
		t.Error("a key that isn't a number was taken:", w.Code)
	}
	var np struct{ Frontarr bool }
	if json.Unmarshal(c.get("/api/now-playing").Body.Bytes(), &np); !np.Frontarr {
		t.Error("Now playing doesn't know Frontarr is paired")
	}
}
