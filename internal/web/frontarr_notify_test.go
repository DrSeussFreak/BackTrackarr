package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Frontarr reads the channel list, has a Discord channel added and sends a
// message, all through BackTrackarr, and never sees a webhook address or
// the bot token. On the Notifications page a Discord channel picked in a
// channel picker is added when the page is saved.
func TestDiscordThroughBackTrackarr(t *testing.T) {
	made := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /users/@me":
			io.WriteString(w, `{"id":"42"}`)
		case "GET /users/@me/guilds":
			io.WriteString(w, `[{"id":"g1","name":"Home"}]`)
		case "GET /guilds/g1/channels":
			io.WriteString(w, `[{"id":"c1","name":"tv","type":0,"position":1},{"id":"c2","name":"movies","type":0,"position":2}]`)
		case "GET /channels/c1/webhooks", "GET /channels/c2/webhooks":
			io.WriteString(w, `[]`)
		case "POST /channels/c1/webhooks":
			made++
			io.WriteString(w, `{"id":"701","name":"BackTrackarr","token":"secrettoken1"}`)
		case "POST /channels/c2/webhooks":
			made++
			io.WriteString(w, `{"id":"702","name":"BackTrackarr","token":"secrettoken2"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()
	old := core.DiscordAPI
	core.DiscordAPI = api.URL
	t.Cleanup(func() { core.DiscordAPI = old })

	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80, Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: "http://127.0.0.1:1", APIKey: "k"}}}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	ctx := context.Background()
	js := map[string]string{"Content-Type": "application/json"}

	// No bot yet: an empty list, and it says so.
	w := c.do("GET", "/api/frontarr/notify/channels", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"bot":false`) || !strings.Contains(w.Body.String(), `"channels":[]`) {
		t.Fatalf("no bot: %d %s", w.Code, w.Body)
	}
	eng.SetNotifySettings(ctx, core.NotifySettings{BotToken: "bot-secret"})

	var list struct {
		Channels []frontarrChannel
		Discord  []frontarrDiscordServer
	}
	read := func() string {
		t.Helper()
		w := c.do("GET", "/api/frontarr/notify/channels", nil, nil)
		list.Channels, list.Discord = nil, nil
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	read()
	if len(list.Channels) != 0 || len(list.Discord) != 1 || len(list.Discord[0].Channels) != 2 || list.Discord[0].Channels[0].Name != "tv" || list.Discord[0].Channels[0].Channel != "" {
		t.Fatalf("discord list: %+v", list)
	}
	// Frontarr asks for #tv; asking twice makes one webhook.
	var ch frontarrChannel
	for i := 0; i < 2; i++ {
		w = c.do("POST", "/api/frontarr/notify/channels", strings.NewReader(`{"discord_id":"c1"}`), js)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ch) != nil || ch.ID == "" || ch.Name != "#tv" {
			t.Fatalf("add: %d %s", w.Code, w.Body)
		}
	}
	if made != 1 {
		t.Fatalf("one webhook, made %d", made)
	}
	body := read()
	if len(list.Channels) != 1 || list.Discord[0].Channels[0].Channel != ch.ID {
		t.Fatalf("after adding: %+v", list)
	}
	if strings.Contains(body, "secrettoken") || strings.Contains(body, "bot-secret") || strings.Contains(body, "webhooks/") {
		t.Fatalf("secrets must stay in BackTrackarr: %s", body)
	}
	if w := c.do("POST", "/api/frontarr/notify/channels", strings.NewReader(`{"discord_id":"nope"}`), js); w.Code != 400 {
		t.Fatalf("unknown channel: %d", w.Code)
	}
	// Frontarr learns that notices are on, and hands over recordings.
	if w := c.do("GET", "/api/me", nil, nil); !strings.Contains(w.Body.String(), `"notifies":true`) {
		t.Fatalf("me: %s", w.Body)
	}
	if w := c.do("POST", "/api/frontarr/notify", strings.NewReader(`{"event":"recorded","title":"Recording finished","description":"Recorded News","show":"News"}`), js); w.Code != 200 || !strings.Contains(w.Body.String(), `"taken":true`) {
		t.Fatalf("recording: %d %s", w.Code, w.Body)
	}
	if w := c.do("POST", "/api/frontarr/notify", strings.NewReader(`{"event":"alert","title":"x"}`), js); w.Code != 400 {
		t.Fatalf("other events aren't Frontarr's to send: %d", w.Code)
	}
	// Sending: a known channel queues, an unknown one and a blank title don't.
	for body, want := range map[string]int{
		`{"channel":"` + ch.ID + `","title":"Now playing: Heat","link":"https://frontarr.example.com/#/title/1","fields":[{"name":"Who","value":"Gwen"}]}`: 200,
		`{"channel":"zzz","title":"x"}`:           404,
		`{"channel":"` + ch.ID + `","title":" "}`: 400,
	} {
		if w := c.do("POST", "/api/frontarr/notify", strings.NewReader(body), js); w.Code != want {
			t.Errorf("%s: %d, want %d", body, w.Code, want)
		}
	}

	// A "watching now" status: what is refused before Discord is asked.
	for body, want := range map[string]int{
		`{"channel":"zzz","who":"7","person":"Gwen","state":"playing","title":"Heat"}`: 404,
		`{"channel":"zzz","who":"7","state":"playing","title":"Heat"}`:                 400,
		`{"channel":"zzz","who":"7","state":"dancing"}`:                                400,
		`{"channel":"zzz","who":"7","state":"stopped"}`:                                200,
	} {
		if w := c.do("POST", "/api/frontarr/watching", strings.NewReader(body), js); w.Code != want {
			t.Errorf("%s: %d, want %d", body, w.Code, want)
		}
	}

	// The page offers #movies (not added yet) in its pickers, and saving
	// with it picked adds it and uses it.
	page := c.get("/notifications").Body.String()
	if !strings.Contains(page, `value="discord:c2" >#movies (added when you save)`) || strings.Contains(page, `value="discord:c1"`) || !strings.Contains(page, `value="`+ch.ID+`" selected>#`) {
		t.Fatal("pickers should list every Discord channel, the one already added by its own id:", page[strings.Index(page, "arr_channel|"):][:600])
	}
	form := url.Values{"arr": {"sonarr"}, "arr_on|sonarr": {"1"}, "arr_channel|sonarr": {"discord:c2"}, "arr_tc|sonarr|health": {"discord:c2"}, "arr_t|sonarr|health": {"1"}}
	if w := c.form("/notifications", form); w.Code != 303 {
		t.Fatal(w.Code)
	}
	set := eng.NotifySettings(ctx)
	if made != 2 || len(set.Channels) != 2 || set.Channels[1].DiscordID != "c2" {
		t.Fatalf("#movies added once: made=%d %+v", made, set.Channels)
	}
	if a := set.Arr["sonarr"]; !a.On || a.Channel != set.Channels[1].ID || a.Triggers["health"].Channel != set.Channels[1].ID {
		t.Fatalf("sonarr should use #movies: %+v", a)
	}
}
