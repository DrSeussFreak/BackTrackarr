package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The notification center: the bell counts new notices, each notice has a
// page with Dismiss, Mute for now and Mute this kind, every app's kinds can
// be changed in one place, and the phone skips paused kinds.
func TestNotificationCenter(t *testing.T) {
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
	set := eng.NotifySettings(ctx)
	set.Channels = []core.NotifyChannel{{ID: "c1", Name: "one", URL: "https://discord.com/api/webhooks/1/x"}}
	set.Arr = map[string]core.ArrNotify{"app:tautulli": {On: true, Channel: "c1"}}
	eng.SetNotifySettings(ctx, set)
	eng.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_buffer","user":"alice","title":"Heat"}`))
	eng.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_error","user":"bob","title":"Ronin"}`))

	type phone struct {
		Notices []struct {
			ID          int64
			Title, Page string
			Kind, From  string
		}
	}
	read := func() phone {
		w := c.do("GET", "/api/notices?after=0", nil, nil)
		var p phone
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return p
	}
	p := read()
	if len(p.Notices) != 2 {
		t.Fatalf("%+v", p)
	}
	var heat int64
	for _, n := range p.Notices {
		if strings.Contains(n.Title, "Heat") {
			heat = n.ID
			if n.Page != "/notices/"+strconv.FormatInt(n.ID, 10) || n.Kind != "Buffering" || n.From != "Tautulli" {
				t.Fatalf("the phone needs the notice's page and kind: %+v", n)
			}
		}
	}
	page := "/notices/" + strconv.FormatInt(heat, 10)

	// The bell shows two new; opening the center reads them.
	if home := c.get("/notifications").Body.String(); !strings.Contains(home, `class="bell-count">2<`) {
		t.Fatal("the bell should count 2 new notices")
	}
	center := c.get("/notices").Body.String()
	if !strings.Contains(center, "Heat") || !strings.Contains(center, `href="`+page+`"`) {
		t.Fatal("the center lists the notice with a link to its page")
	}
	if strings.Contains(c.get("/notifications").Body.String(), `class="bell-count"`) {
		t.Fatal("seen notices aren't new")
	}

	// Its own page.
	body := c.get(page).Body.String()
	for _, want := range []string{"Dismiss", "Mute for now", "1 hour", "8 hours", "1 day", "1 week", "Until I turn it back on", "Mute this kind", "Make it silent", "Buffering", "/notifications#n-app:tautulli"} {
		if !strings.Contains(body, want) {
			t.Fatalf("notice page lacks %q", want)
		}
	}

	// Mute for now: off the phone, listed as paused.
	if w := c.form("/notices/kind", url.Values{"kind": {"app:tautulli|buffer"}, "do": {"pause:8h"}, "back": {page}}); w.Code != 303 || w.Header().Get("Location") != page {
		t.Fatal(w.Code, w.Header())
	}
	if !eng.KindPaused(ctx, "app:tautulli|buffer") {
		t.Fatal("paused")
	}
	for _, n := range read().Notices {
		if n.ID == heat {
			t.Fatal("a paused kind reached the phone")
		}
	}
	eng.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_buffer","user":"alice","title":"Thief"}`))
	if l := eng.RecentNotices(ctx)[0]; l.Status != "paused" {
		t.Fatalf("logged as paused: %+v", l)
	}
	if !strings.Contains(c.get(page).Body.String(), "End the pause now") {
		t.Fatal("a paused kind can be resumed from its page")
	}

	// Mute this kind, then back on.
	c.form("/notices/kind", url.Values{"kind": {"app:tautulli|buffer"}, "do": {"mute"}})
	if _, muted, _ := eng.MuteInfo(ctx, "app:tautulli|buffer"); !muted {
		t.Fatal("muted")
	}
	c.form("/notices/kind", url.Values{"kind": {"app:tautulli|buffer"}, "do": {"on"}})
	if k, _ := eng.KindInfo(ctx, "app:tautulli|buffer"); k.State() != "on" {
		t.Fatalf("on again: %+v", k)
	}

	// Every app's kinds in one place.
	kinds := c.get("/notices/kinds").Body.String()
	for _, want := range []string{"BackTrackarr", "Tautulli", "Buffering", "Someone finished something", "Pause: 1 week", `id="k-app:tautulli"`,
		"Also mutes &ldquo;Stopped, paused or resumed&rdquo;"} {
		if !strings.Contains(kinds, want) {
			t.Fatalf("kinds page lacks %q", want)
		}
	}

	// Dismiss, with undo.
	w := c.form(page+"/dismiss", nil)
	if w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "undo=") {
		t.Fatal(w.Code, w.Header())
	}
	center = c.get(w.Header().Get("Location")).Body.String()
	if !strings.Contains(center, "Undo") || strings.Contains(center, `href="`+page+`"`) {
		t.Fatal("a dismissed notice leaves the center, with Undo offered")
	}
	for _, n := range read().Notices {
		if n.ID == heat {
			t.Fatal("a dismissed notice reached the phone")
		}
	}
	c.form(page+"/dismiss", url.Values{"undo": {"1"}})
	if !strings.Contains(c.get("/notices").Body.String(), `href="`+page+`"`) {
		t.Fatal("undo brings it back")
	}
	// Clear all, and undo.
	c.form("/notices/dismiss-all", url.Values{"upto": {"999999"}})
	if strings.Contains(c.get("/notices").Body.String(), `href="`+page+`"`) {
		t.Fatal("cleared")
	}
	if l, _ := eng.NoticeByID(ctx, heat); !l.Dismissed {
		t.Fatal("cleared notices are dismissed")
	}
	// Dismissed notices are kept but never listed again: no Dismissed tab,
	// and "All" (an old link) leaves them out too.
	for _, addr := range []string{"/notices", "/notices?show=all", "/notices?show=dismissed"} {
		body := c.get(addr).Body.String()
		if strings.Contains(body, `href="`+page+`"`) || strings.Contains(body, "show=dismissed") {
			t.Fatalf("%s lists dismissed notices", addr)
		}
	}
	var api struct {
		Items     []struct{ ID int64 }
		Dismissed int
	}
	if json.Unmarshal(c.get("/api/notices/center?show=all").Body.Bytes(), &api); api.Dismissed == 0 || len(api.Items) == 0 {
		t.Fatalf("the API still counts and lists dismissed notices: %+v", api)
	}
}
