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

// A connection is added and changed from its section, and what it keeps
// secret is never on the page again.
func TestNotificationSections(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	page := c.get("/notifications").Body.String()
	for _, id := range []string{"backtrackarr", "discord", "webhooks", "apprise", "telegram"} {
		if !strings.Contains(page, `class="nsec" id="`+id+`"`) {
			t.Errorf("no %s section", id)
		}
	}
	conn := func() core.NotifyConnection {
		t.Helper()
		l := eng.NotifySettings(context.Background()).Connections
		if len(l) != 1 {
			t.Fatalf("connections: %d", len(l))
		}
		return l[0]
	}
	f := url.Values{"kind": {"webhook"}, "name": {"Home"}, "on": {"1"}, "url": {"http://localhost:9000/hidden-path"}, "method": {"POST"}, "username": {"me"}, "password": {"hidden-pass"},
		"headers": {"X-Key: hidden-key\n"}, "send": {"pick"}, "kinds": {"event|watched"}}
	c.form("/notifications/connection", f)
	first := conn()
	page = c.get("/notifications").Body.String()
	if strings.Contains(page, "hidden-") {
		t.Error("a secret is on the page")
	}
	for _, want := range []string{"Home", "http://localhost:9000", "X-Key: (saved)", "Sends 1 kind you picked", "What to send, and where"} {
		if !strings.Contains(page, want) {
			t.Errorf("page should contain %q", want)
		}
	}
	// Changed with the secret boxes left as the page shows them.
	c.form("/notifications/connection", url.Values{"id": {first.ID}, "kind": {"webhook"}, "name": {"Home 2"}, "method": {"PUT"}, "username": {"me"}, "headers": {"X-Key: (saved)"}, "send": {"all"}})
	if n := conn(); n.Name != "Home 2" || n.On || n.Method != "PUT" || n.URL != first.URL || n.Password != "hidden-pass" || n.Headers[0][1] != "hidden-key" {
		t.Errorf("after a change: %+v", n)
	}
	c.form("/notifications/connection", url.Values{"kind": {"apprise"}, "url": {"http://localhost:8000"}}) // neither key nor URLs
	conn()
	c.form("/notifications/connection/remove", url.Values{"id": {first.ID}, "section": {"webhooks"}})
	if l := eng.NotifySettings(context.Background()).Connections; len(l) != 0 {
		t.Errorf("still there: %+v", l)
	}
}
