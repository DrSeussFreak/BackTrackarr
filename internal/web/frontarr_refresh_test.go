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
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Frontarr's Refresh reads Plex and the *arr apps again, once, without
// changing anything there, and only for the paired key.
func TestFrontarrRefresh(t *testing.T) {
	var reads, writes atomic.Int32
	hold := make(chan struct{})
	other := func(plexToo bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || strings.Contains(r.URL.Path, "refresh") {
				writes.Add(1)
			}
			switch p := r.URL.Path; {
			case plexToo && p == "/library/sections":
				reads.Add(1)
				<-hold
				io.WriteString(w, `{"MediaContainer":{"Directory":[]}}`)
			case plexToo && p == "/identity":
				io.WriteString(w, `{"MediaContainer":{"machineIdentifier":"m"}}`)
			case plexToo:
				io.WriteString(w, `{"MediaContainer":{}}`)
			default:
				io.WriteString(w, `[]`)
			}
		}))
	}
	px, sonarr := other(true), other(false)
	defer px.Close()
	defer sonarr.Close()
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{AdminUser: "admin", AdminPassword: "s3cret-owner", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80,
		Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: sonarr.URL, APIKey: "k"}}}
	eng := core.New(context.Background(), cfg, st, plex.NewClient(px.URL, "tok"), nil, log)
	h := New(cfg, st, eng, log).Handler()
	c := signIn(t, h, "10.9.8.1", "admin", "s3cret-owner")

	stranger := newClient(t, h, "10.9.8.2")
	for _, m := range []string{"GET", "POST"} {
		if w := stranger.do(m, "/api/frontarr/refresh", nil, map[string]string{"Accept": "application/json", "Authorization": "Bearer wrong"}); w.Code != 401 && w.Code != 403 {
			t.Errorf("%s without the key: %d", m, w.Code)
		}
	}
	if len(eng.Jobs.List()) != 0 {
		t.Fatal("a stranger started it")
	}
	ask := func(method string, want int) refreshState {
		t.Helper()
		w := c.do(method, "/api/frontarr/refresh", nil, nil)
		var out refreshState
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body)
		}
		return out
	}
	if s := ask("POST", 202); !*s.Started || !s.Running || len(s.Jobs) != 2 || s.FinishedAt != 0 {
		t.Fatalf("first: %+v", s)
	}
	find := func(s refreshState, name string) string {
		for _, j := range s.Jobs {
			if j.Name == name {
				return j.State
			}
		}
		return ""
	}
	until := func(ok func(refreshState) bool) refreshState {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if s := ask("GET", 200); ok(s) {
				return s
			}
		}
		t.Fatalf("still %+v", ask("GET", 200))
		return refreshState{}
	}
	until(func(s refreshState) bool { return find(s, jobReadArr) != core.JobRunning && reads.Load() == 1 })
	ask("POST", 202) // the *arr reading was done, so that one runs again; Plex's goes on
	until(func(s refreshState) bool { return find(s, jobReadArr) != core.JobRunning })
	eng.Jobs.Start(eng.Context(), jobReadArr, func(context.Context, func(string)) error { <-hold; return nil })
	if s := ask("POST", 200); *s.Started || !s.Running {
		t.Fatalf("both were running: %+v", s)
	}
	if reads.Load() != 1 {
		t.Error("Plex was read twice at once")
	}
	close(hold)
	if s := until(func(s refreshState) bool { return !s.Running }); s.FinishedAt == 0 {
		t.Errorf("finished: %+v", s)
	}
	eng.Jobs.Wait(10 * time.Second)
	if writes.Load() != 0 {
		t.Error("something was asked to change or scan")
	}
}
