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
	st, err := store.Open(t.TempDir())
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
	if len(got) != 1 || got[0].Fields["token"] != "hidden-token" {
		t.Fatalf("%+v", got)
	}
	form.Set("id", got[0].ID)
	form.Set("f_token", "")
	form.Set("f_topics", "den")
	c.form("/notifications/connection", form)
	got = eng.NotifySettings(context.Background()).Connections
	if len(got) != 1 || got[0].Fields["token"] != "hidden-token" || got[0].Fields["topics"] != "den" {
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
