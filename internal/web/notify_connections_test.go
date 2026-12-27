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
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	page := c.get("/notifications").Body.String()
	for _, id := range []string{"backtrackarr", "apps", "discord", "webhooks", "apprise", "telegram"} {
		if !strings.Contains(page, `class="nsec" id="`+id+`"`) {
			t.Errorf("no %s section", id)
		}
	}
	conn := func() core.NotifyConnection {
		t.Helper()
		l := eng.NotifySettings(context.Background()).Connections
		if len(l) != 2 { // and BackTrackarr itself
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
	for _, want := range []string{"Home", "http://localhost:9000", "X-Key: (saved)", "Sends 1 kind you picked", "When, and about whom"} {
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
	if l := eng.NotifySettings(context.Background()).Connections; len(l) != 1 {
		t.Errorf("still there: %+v", l)
	}
}

// Discord is in the menu only while it is used, like every other place. What
// counts without it stays within reach, and links to an app still find it.
func TestDiscordLeavesTheMenu(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80, Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: "http://127.0.0.1:1", APIKey: "k"}}}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	set := func() core.NotifySettings { return eng.NotifySettings(context.Background()) }
	check := func(when string, in bool) {
		t.Helper()
		p := c.get("/notifications").Body.String()
		i := strings.Index(p, `id="nsec-nav"`)
		if menu := p[i : i+strings.Index(p[i:], "</nav>")]; strings.Contains(menu, "#discord") != in || !strings.Contains(menu, "#apps") {
			t.Errorf("%s: %s", when, menu)
		}
		add := p[strings.Index(p, `id="add"`):]
		if !strings.Contains(add, `href="#discord"`) || strings.Contains(add, `>Discord <span class="ok small">On`) != in {
			t.Errorf("%s: Add connection", when)
		}
		for _, id := range []string{"events", "n-sonarr"} {
			if n := strings.Count(p, `id="`+id+`"`); n != 1 {
				t.Errorf("%s: %d of %s", when, n, id)
			}
		}
		if strings.Count(p, `name="digest_hour"`) != 1 || strings.Contains(p, `name="arr_on|sonarr"`) != in {
			t.Errorf("%s: the switches", when)
		}
	}
	check("new", false)
	c.form("/notifications/limits", url.Values{"digest_hour": {"6"}, "people|watched": {"Ann"}})
	c.form("/notifications/channel", url.Values{"name": {"TV"}, "url": {"https://discord.com/api/webhooks/1/abc"}})
	check("with a channel", true)
	// Saving the Discord part keeps the hour and the people.
	c.form("/notifications", url.Values{"on|watched": {"1"}, "channel|watched": {set().Channels[0].ID}, "mention|watched": {"@here"}})
	if s := set(); s.DigestHour != 6 || !s.Rules["watched"].On || s.Rules["watched"].Mention != "@here" || len(s.Rules["watched"].People) != 1 {
		t.Errorf("saved: %+v", s)
	}
	// And the other way round.
	c.form("/notifications/limits", url.Values{"digest_hour": {"7"}})
	if s := set(); s.DigestHour != 7 || !s.Rules["watched"].On || s.Rules["watched"].Mention != "@here" || len(s.Rules["watched"].People) != 0 {
		t.Errorf("limits: %+v", s)
	}
	c.form("/notifications/channel/remove", url.Values{"id": {set().Channels[0].ID}})
	check("removed", false)
}
