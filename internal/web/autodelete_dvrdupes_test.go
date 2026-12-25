package web

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The switch for removing recordings Sonarr has also downloaded starts off,
// can be turned on and off, and the list of what it would remove is shown
// only when asked for.
func TestDVRDupesSwitchAndList(t *testing.T) {
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, st, core.New(context.Background(), cfg, st, plex.NewClient("http://127.0.0.1:1", "x"), nil, log), log)
	c := newClient(t, s.Handler(), "10.0.0.7")
	page := c.get("/autodelete").Body.String()
	for _, want := range []string{"Recordings Sonarr has also downloaded", "<b>Off.</b>", `href="/autodelete?dupes=1#dvr-dupes"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page should contain %q", want)
		}
	}
	if strings.Contains(page, `action="/autodelete/dvr-dupes/clean"`) {
		t.Error("the clean-up button belongs with the list, and only when something would go")
	}
	if s.eng.DVRDupesOn(context.Background()) {
		t.Fatal("off by default")
	}
	if w := c.form("/autodelete/dvr-dupes", url.Values{"on": {"1"}}); w.Code != 303 {
		t.Fatalf("turn on: %d", w.Code)
	}
	if !s.eng.DVRDupesOn(context.Background()) {
		t.Fatal("not turned on")
	}
	if p := c.get("/autodelete").Body.String(); !strings.Contains(p, "no library is marked as holding DVR recordings") {
		t.Error("turning it on with no DVR library should say nothing will be removed")
	}
	if p := c.get("/autodelete?dupes=1").Body.String(); !strings.Contains(p, "No Plex library is marked as holding DVR recordings yet.") || !strings.Contains(p, "<b>On.</b>") {
		t.Error("the list should say why it is empty")
	}
	c.form("/autodelete/dvr-dupes", url.Values{"on": {"0"}})
	if s.eng.DVRDupesOn(context.Background()) {
		t.Fatal("not turned off")
	}
}
