package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The phone reads the latest notices, newer than the last it saw, and a
// kind muted on the page stays off the phone. The page's Mute button works.
func TestPhoneNoticesAndMuteButton(t *testing.T) {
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

	type got struct {
		Notices []struct {
			ID    int64
			Title string
		}
		Last int64
	}
	read := func(after string) got {
		w := c.do("GET", "/api/notices?after="+after, nil, nil)
		var g got
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &g) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return g
	}
	all := read("0")
	if len(all.Notices) != 2 || all.Last == 0 {
		t.Fatalf("both notices: %+v", all)
	}
	if n := read(strings.TrimSpace(jsonInt(all.Last))); len(n.Notices) != 0 {
		t.Fatalf("nothing newer: %+v", n)
	}
	// The page shows Mute this kind, and pressing it keeps buffering off the phone.
	if page := c.get("/notifications").Body.String(); !strings.Contains(page, "Mute this kind") {
		t.Fatal("no Mute button")
	}
	if w := c.form("/notifications/mute", url.Values{"mute": {"app:tautulli|buffer"}, "off": {"1"}}); w.Code != 303 {
		t.Fatal(w.Code)
	}
	// Its notices are gone from the page; the kind is turned back on in Notices by app.
	if page := c.get("/notifications").Body.String(); strings.Contains(page, "Heat") {
		t.Fatal("a muted notice is still listed")
	}
	if page := c.get("/notices/kinds").Body.String(); !strings.Contains(page, "app:tautulli|buffer") {
		t.Fatal("the muted kind can't be turned back on")
	}
	for _, n := range read("0").Notices {
		if strings.Contains(n.Title, "Heat") {
			t.Fatal("a muted kind reached the phone")
		}
	}
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }
