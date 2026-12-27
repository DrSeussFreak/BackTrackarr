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

// A service's secret is kept when its box is left empty, never shown, and can
// be taken out; and its page has every app's switches.
func TestServiceConnectionForm(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	form := url.Values{"kind": {"ntfy"}, "name": {"Phone"}, "on": {"1"}, "f_topics": {"home"}, "f_priority": {"3"}, "f_token": {"hidden-token"}, "send": {"pick"}, "kinds": {"event|watched"}}
	c.form("/notifications/connection", form)
	got := eng.NotifySettings(context.Background()).Connections
	if len(got) != 2 || got[0].Fields["token"] != "hidden-token" {
		t.Fatalf("%+v", got)
	}
	form.Set("id", got[0].ID)
	form.Set("f_token", "")
	form.Set("f_topics", "den")
	c.form("/notifications/connection", form)
	got = eng.NotifySettings(context.Background()).Connections
	if len(got) != 2 || got[0].Fields["token"] != "hidden-token" || got[0].Fields["topics"] != "den" {
		t.Fatalf("after a change: %+v", got)
	}
	page := c.get("/notifications").Body.String()
	if strings.Contains(page, "hidden-token") || !strings.Contains(page, "Saved. Leave empty to keep it") {
		t.Error("the secret is on the page, or isn't said to be saved")
	}
	for _, s := range core.ConnServices {
		if !strings.Contains(page, `<a href="#`+s.Kind+`">`) || !strings.Contains(page, `id="`+s.Kind+`"`) {
			t.Errorf("%s can't be added", s.Label)
		}
	}
	form.Set("forget_token", "1")
	c.form("/notifications/connection", form)
	if got = eng.NotifySettings(context.Background()).Connections; got[0].Fields["token"] != "" {
		t.Error("the secret couldn't be removed")
	}
}

// Switched off, a new connection needs nothing filled in and isn't added; a
// saved one leaves the menu but stays under Add connection.
func TestConnectionOffLeavesTheMenu(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	menu := func() string {
		p := c.get("/notifications").Body.String()
		if strings.Contains(p, "same as Discord") {
			t.Error("the same as Discord is still offered")
		}
		i := strings.Index(p, `id="nsec-nav"`)
		return p[i : i+strings.Index(p[i:], "</nav>")]
	}
	here := c.get("/notifications").Body.String()
	here = here[strings.Index(here, `id="backtrackarr"`):]
	if here = here[:strings.Index(here, "</form>")]; !strings.Contains(here, `value="pick" selected`) || !strings.Contains(here, `value="event|alert" checked`) || strings.Contains(here, `value="event|playing" checked`) {
		t.Error("BackTrackarr should start with the usual kinds ticked, so saving keeps them")
	}
	if m := menu(); strings.Contains(m, "#webhooks") || strings.Contains(m, "#telegram") || strings.Contains(m, "#discord") || !strings.Contains(m, "#apps") {
		t.Errorf("menu with nothing on: %s", m)
	}
	c.form("/notifications/connection", url.Values{"kind": {"webhook"}, "method": {"POST"}, "send": {"all"}})
	if l := eng.NotifySettings(context.Background()).Connections; len(l) != 1 {
		t.Fatalf("added %+v", l)
	}
	f := url.Values{"kind": {"webhook"}, "on": {"1"}, "url": {"http://localhost:9000/x"}, "method": {"POST"}, "send": {"all"}}
	c.form("/notifications/connection", f)
	if !strings.Contains(menu(), "#webhooks") {
		t.Error("not in the menu while on")
	}
	f.Set("id", eng.NotifySettings(context.Background()).Connections[0].ID)
	f.Del("on")
	c.form("/notifications/connection", f)
	if l := eng.NotifySettings(context.Background()).Connections; len(l) != 2 || l[0].On || strings.Contains(menu(), "#webhooks") {
		t.Errorf("after off: %+v", l)
	}
}
