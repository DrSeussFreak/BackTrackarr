package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Each webhook event becomes a notice with a plain title, and belongs to
// one trigger.
func TestArrNoticeForEveryTrigger(t *testing.T) {
	for _, c := range []struct{ body, trigger, title, field string }{
		{`{"eventType":"Grab","series":{"title":"Wayne","year":2019},"episodes":[{"seasonNumber":1,"episodeNumber":3}],"release":{"quality":"WEBDL-1080p","indexer":"Nyaa","size":1073741824},"downloadClient":"SAB"}`, "grab", "Grabbed: Wayne (2019) S01E03", "WEBDL-1080p"},
		{`{"eventType":"Download","movie":{"title":"Heat","year":1995},"movieFile":{"quality":"Bluray-1080p","relativePath":"Heat.mkv"}}`, "import", "Imported: Heat (1995)", "Heat.mkv"},
		{`{"eventType":"Download","isUpgrade":true,"movie":{"title":"Heat","year":1995}}`, "upgrade", "Upgraded: Heat (1995)", ""},
		{`{"eventType":"SeriesAdd","series":{"title":"Wayne"}}`, "added", "Added: Wayne", ""},
		{`{"eventType":"MovieAdded","movie":{"title":"Heat"}}`, "added", "Added: Heat", ""},
		{`{"eventType":"SeriesDelete","series":{"title":"Wayne"},"deletedFiles":true}`, "deleted", "Deleted: Wayne", "Deleted too"},
		{`{"eventType":"EpisodeFileDelete","series":{"title":"Wayne"},"episodes":[{"seasonNumber":1,"episodeNumber":1},{"seasonNumber":1,"episodeNumber":2}],"deleteReason":"manual"}`, "file_deleted", "File deleted: Wayne S01E01+E02", "by hand or by auto-delete"},
		{`{"eventType":"MovieFileDelete","movie":{"title":"Heat"},"deleteReason":"upgrade"}`, "file_replaced", "File deleted: Heat", "Replaced by an upgrade"},
		{`{"eventType":"Rename","series":{"title":"Wayne"}}`, "rename", "Renamed: Wayne", ""},
		{`{"eventType":"ManualInteractionRequired","movie":{"title":"Heat"}}`, "manual", "Needs you: Heat", ""},
		{`{"eventType":"Health","level":"warning","message":"Indexer down"}`, "health", "Health problem in sonarr", "warning"},
		{`{"eventType":"HealthRestored","message":"Indexer down"}`, "health_ok", "Health restored in sonarr", ""},
		{`{"eventType":"ApplicationUpdate","previousVersion":"4.0.1","newVersion":"4.0.2"}`, "update", "sonarr updated itself", "4.0.2"},
		{`{"eventType":"SomethingNew","series":{"title":"Wayne"}}`, "other", "SomethingNew: Wayne", ""},
	} {
		n, trigger, ok := arrNotice("sonarr", []byte(c.body))
		if !ok || trigger != c.trigger || n.Title != c.title {
			t.Errorf("%s: got %v %q %q", c.body, ok, trigger, n.Title)
		}
		all := n.Description
		for _, f := range n.Fields {
			all += " " + f[1]
		}
		if c.field != "" && !strings.Contains(all, c.field) {
			t.Errorf("%s: %q should mention %q", c.trigger, all, c.field)
		}
	}
	if _, _, ok := arrNotice("sonarr", []byte(`{"eventType":"Test"}`)); ok {
		t.Error("a test event is not announced")
	}
	// Every trigger the code can name is one the page lists.
	listed := map[string]bool{}
	for _, tr := range ArrTriggers {
		listed[tr.ID] = true
	}
	for _, id := range []string{"grab", "import", "upgrade", "added", "deleted", "file_deleted", "file_replaced", "rename", "manual", "health", "health_ok", "update", "other"} {
		if !listed[id] {
			t.Errorf("trigger %s isn't on the page", id)
		}
	}
}

// An instance's events go to its own channel, one trigger can go elsewhere
// or be off, and a delete BackTrackarr did through the app is announced by
// the app's event, not a second time.
func TestArrEventsGoToTheirChannels(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]string{} // channel path -> titles
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Embeds []struct{ Title string }
		}
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		got[r.URL.Path] = append(got[r.URL.Path], body.Embeds[0].Title)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discord.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })

	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, _ := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetNotifySettings(ctx, NotifySettings{
		Channels: []NotifyChannel{{ID: "tv", Name: "TV", URL: discord.URL + "/tv"}, {ID: "movies", Name: "Movies", URL: discord.URL + "/movies"}, {ID: "alerts", Name: "Alerts", URL: discord.URL + "/alerts"}},
		Rules:    map[string]NotifyRule{"deleted": {On: true, Channel: "alerts"}},
		Arr: map[string]ArrNotify{
			"sonarr": {On: true, Channel: "tv", Triggers: map[string]ArrTriggerRule{"health": {Channel: "alerts"}, "grab": {Off: true}}},
			"radarr": {On: false, Channel: "movies"},
		}})
	send := func(instance, body string) {
		t.Helper()
		if _, err := e.ArrEvent(ctx, instance, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	send("sonarr", `{"eventType":"Download","series":{"id":5,"title":"Andor"},"episodes":[{"seasonNumber":1,"episodeNumber":1}]}`)
	send("sonarr", `{"eventType":"Health","message":"Indexer down"}`)
	send("sonarr", `{"eventType":"Grab","series":{"id":5,"title":"Andor"}}`)   // off
	send("radarr", `{"eventType":"Download","movie":{"id":7,"title":"Heat"}}`) // the app is off
	send("sonarr", `{"eventType":"Test"}`)                                     // never announced
	send("sonarr", `{"eventType":"EpisodeFileDelete","series":{"id":5,"title":"Andor"},"episodes":[{"seasonNumber":1,"episodeNumber":2}],"deleteReason":"manual"}`)
	// BackTrackarr's own record of a delete through Sonarr stays quiet; one
	// of a Plex recording is still announced.
	e.logDelete(ctx, store.DeleteLogRow{Instance: "sonarr", Title: "Andor", Item: "S01E02", Status: "deleted"})
	e.logDelete(ctx, store.DeleteLogRow{Instance: "Plex DVR: TV", Title: "Jeopardy!", Item: "S40E01", Status: "deleted"})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got["/tv"]) + len(got["/alerts"]) + len(got["/movies"])
		mu.Unlock()
		if n >= 4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond) // anything that shouldn't have been sent would be here by now
	mu.Lock()
	defer mu.Unlock()
	if tv := strings.Join(got["/tv"], " | "); tv != "Imported: Andor S01E01 | File deleted: Andor S01E02" {
		t.Errorf("TV channel got %q", tv)
	}
	if al := strings.Join(got["/alerts"], " | "); al != "Health problem in sonarr | Jeopardy! S40E01" {
		t.Errorf("Alerts channel got %q", al)
	}
	if len(got["/movies"]) != 0 {
		t.Errorf("an app that's off sent %v", got["/movies"])
	}
}

// With a bot token the channel list is read from Discord, and picking a
// channel makes its webhook and adds it; picking it again adds nothing.
func TestDiscordChannelsAreReadAndUsed(t *testing.T) {
	made := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /users/@me":
			io.WriteString(w, `{"id":"42"}`)
		case "GET /users/@me/guilds":
			io.WriteString(w, `[{"id":"g1","name":"Home"}]`)
		case "GET /guilds/g1/channels":
			io.WriteString(w, `[{"id":"c9","name":"voice","type":2,"position":0},{"id":"cat","name":"Media","type":4,"position":1},
			 {"id":"c2","name":"movies","type":0,"position":2,"parent_id":"cat"},{"id":"c1","name":"tv","type":0,"position":1,"parent_id":"cat"}]`)
		case "GET /channels/c1/webhooks":
			if made > 0 {
				io.WriteString(w, `[{"id":"777","name":"BackTrackarr","token":"abc"}]`)
			} else {
				io.WriteString(w, `[{"id":"1","name":"Someone else","token":"zzz"}]`)
			}
		case "POST /channels/c1/webhooks":
			made++
			io.WriteString(w, `{"id":"777","name":"BackTrackarr","token":"abc"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()
	old := DiscordAPI
	DiscordAPI = api.URL
	t.Cleanup(func() { DiscordAPI = old })

	e, _ := deleteEngine(t, "http://127.0.0.1:1")
	ctx := context.Background()
	if s, err := e.DiscordServers(ctx); err != nil || s != nil {
		t.Fatalf("no token: %v %v", s, err)
	}
	e.SetNotifySettings(ctx, NotifySettings{BotToken: "wrong"})
	if _, err := e.DiscordServers(ctx); err == nil || !strings.Contains(err.Error(), "bot token") {
		t.Fatalf("a wrong token should say so: %v", err)
	}
	e.SetNotifySettings(ctx, NotifySettings{BotToken: "tok"})
	servers, err := e.DiscordServers(ctx)
	if err != nil || len(servers) != 1 || len(servers[0].Channels) != 2 || servers[0].Channels[0].Name != "tv" || servers[0].Channels[0].Category != "Media" {
		t.Fatalf("channels: %+v %v", servers, err)
	}
	if link, err := e.DiscordInvite(ctx); err != nil || !strings.Contains(link, "client_id=42") || !strings.Contains(link, "permissions=536871936") {
		t.Fatalf("invite: %q %v", link, err)
	}
	if link, err := e.DiscordInviteFull(ctx); err != nil || !strings.Contains(link, "client_id=42") || !strings.HasSuffix(link, "permissions=8") {
		t.Fatalf("full invite: %q %v", link, err)
	}
	for i := 0; i < 2; i++ {
		ch, err := e.DiscordUseChannel(ctx, "c1")
		if err != nil || ch.Name != "#tv" || ch.ID == "" || ch.DiscordID != "c1" {
			t.Fatalf("use: %+v %v", ch, err)
		}
	}
	set := e.NotifySettings(ctx)
	if made != 1 || len(set.Channels) != 1 || set.Channels[0].URL != "https://discord.com/api/webhooks/777/abc" || !ValidWebhook(set.Channels[0].URL) || set.BotToken != "tok" {
		t.Fatalf("added once, as a real webhook address: made=%d %+v", made, set.Channels)
	}
	if _, err := e.DiscordUseChannel(ctx, "c9"); err == nil {
		t.Fatal("a voice channel can't be used")
	}
}
