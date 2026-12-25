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

// The Notifications page lists each Sonarr or Radarr with its triggers, and
// saves an app's channel, a trigger switched off, and a trigger's own channel.
func TestNotificationsForArrEvents(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80, Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: "http://127.0.0.1:1", APIKey: "k"}}}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	hook := func(n string) string { return "https://discord.com/api/webhooks/" + n + "/abc" }
	c.form("/notifications/channel", url.Values{"name": {"TV"}, "url": {hook("1")}})
	c.form("/notifications/channel", url.Values{"name": {"Alerts"}, "url": {hook("2")}})
	set := eng.NotifySettings(context.Background())
	if len(set.Channels) != 2 {
		t.Fatalf("channels: %+v", set.Channels)
	}
	tv, alerts := set.Channels[0].ID, set.Channels[1].ID

	page := c.get("/notifications").Body.String()
	for _, want := range []string{"From your other apps", `name="arr_on|app:other"`, "/webhook/app/other/hook", `name="arr_on|sonarr"`, `name="arr_t|sonarr|grab"`, `name="arr_tc|sonarr|health"`, "Health problem", "Pick channels from a list instead", `name="token"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page should contain %q", want)
		}
	}
	// Every trigger ticked except grab; health goes to Alerts.
	form := url.Values{"arr": {"sonarr"}, "arr_on|sonarr": {"1"}, "arr_channel|sonarr": {tv}, "arr_mention|sonarr": {"@here"},
		"arr_tc|sonarr|health": {alerts}, "arr_tc|sonarr|import": {"not-a-channel"}}
	for _, id := range []string{"import", "upgrade", "added", "deleted", "file_deleted", "file_replaced", "rename", "manual", "health", "health_ok", "update", "other"} {
		form.Set("arr_t|sonarr|"+id, "1")
	}
	if w := c.form("/notifications", form); w.Code != 303 {
		t.Fatal(w.Code)
	}
	a := eng.NotifySettings(context.Background()).Arr["sonarr"]
	if !a.On || a.Channel != tv || a.Mention != "@here" || !a.Triggers["grab"].Off || a.Triggers["health"].Channel != alerts || len(a.Triggers) != 2 {
		t.Fatalf("saved: %+v", a)
	}
	if p := c.get("/notifications").Body.String(); !strings.Contains(p, `name="arr_on|sonarr" value="1" checked`) || strings.Contains(p, `name="arr_t|sonarr|grab" value="1" checked`) {
		t.Error("the saved choices should show")
	}
	// Removing the app's channel switches it off; a trigger's own channel
	// falls back to the app's.
	c.form("/notifications/channel/remove", url.Values{"id": {alerts}})
	if a := eng.NotifySettings(context.Background()).Arr["sonarr"]; !a.On || a.Triggers["health"].Channel != "" {
		t.Fatalf("after removing Alerts: %+v", a)
	}
	c.form("/notifications/channel/remove", url.Values{"id": {tv}})
	if a := eng.NotifySettings(context.Background()).Arr["sonarr"]; a.On || a.Channel != "" {
		t.Fatalf("after removing TV: %+v", a)
	}
	// The bot token is kept, never shown, and can be forgotten.
	c.form("/notifications/discord", url.Values{"token": {"secret-bot-token"}})
	if eng.NotifySettings(context.Background()).BotToken != "secret-bot-token" {
		t.Fatal("token not saved")
	}
	c.form("/notifications/discord", url.Values{"forget": {"1"}})
	if eng.NotifySettings(context.Background()).BotToken != "" {
		t.Fatal("token not forgotten")
	}
}
