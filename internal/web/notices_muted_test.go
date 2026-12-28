package web

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Muted means not hearing of it at all: not in the center, its JSON, the
// bell, the phone's list or Notifications, however old. Critical ones stay.
func TestMutedNoticesAreNotShown(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", TautulliURL: "http://127.0.0.1:1", TautulliKey: "k"}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	ctx := context.Background()
	buffer := func(title string) {
		eng.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_buffer","user":"alice","title":"`+title+`"}`))
	}
	places := []string{"/api/notices/center?show=all", "/api/notices?after=0", "/notifications", "/notices"}
	see := func(when, title string, want bool) {
		t.Helper()
		for _, p := range places {
			if got := strings.Contains(c.get(p).Body.String(), title); got != want {
				t.Errorf("%s: %q on %s: %v", when, title, p, got)
			}
		}
	}
	buffer("Heat")
	see("before", "Heat", true)
	if err := eng.SetMuted(ctx, "app:tautulli|buffer", true); err != nil {
		t.Fatal(err)
	}
	_ = eng.SetMuted(ctx, "event|alert", true)
	buffer("Ronin")
	eng.SetAlert(ctx, "frontarr", "Frontarr is quiet")
	see("muted", "Heat", false)
	see("muted", "Ronin", false)
	see("muted", "Frontarr is quiet", false)
	if n := c.get("/api/notices/center").Body.String(); !strings.Contains(n, `"unread":0`) {
		t.Errorf("the bell counts muted notices: %s", n)
	}

	eng.SetAlert(ctx, "backup", "The last backup failed")
	for _, p := range places[:2] {
		if !strings.Contains(c.get(p).Body.String(), "The last backup failed") {
			t.Errorf("a critical notice is missing from %s", p)
		}
	}
	page := c.get("/notices").Body.String()
	if !strings.Contains(page, "Critical:") || strings.Contains(page, "before you muted") {
		t.Error("the center should call it critical")
	}
	// Clear all counts what was listed.
	if w := c.form("/notices/dismiss-all", url.Values{"upto": {"99"}}); !strings.HasSuffix(w.Header().Get("Location"), "cleared=1") {
		t.Errorf("cleared: %s", w.Header().Get("Location"))
	}

	// Turned back on: what it missed doesn't come back, new ones do.
	_ = eng.SetMuted(ctx, "app:tautulli|buffer", false)
	if strings.Contains(c.get("/notices").Body.String(), "Ronin") {
		t.Error("what came in while muted came back")
	}
	buffer("Sneakers")
	see("back on", "Sneakers", true)
}
