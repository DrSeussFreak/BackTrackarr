package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Other apps report through one address each: Lidarr in Sonarr's shape,
// Bazarr and the rest as a title and a message, Plex through its own
// webhook. Each goes to its app's channel, and an app that is off is quiet.
func TestOtherAppsReport(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]string{}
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

	e, _ := deleteEngine(t, "http://127.0.0.1:1")
	e.cfg.More.LidarrURL, e.cfg.More.BazarrURL, e.cfg.PlexURL = "http://lidarr.example.com", "http://bazarr.example.com", "http://plex.example.com"
	ctx := context.Background()
	on := func(ch string) ArrNotify { return ArrNotify{On: true, Channel: ch} }
	e.SetNotifySettings(ctx, NotifySettings{
		Channels: []NotifyChannel{{ID: "music", URL: discord.URL + "/music"}, {ID: "subs", URL: discord.URL + "/subs"}, {ID: "plex", URL: discord.URL + "/plex"}, {ID: "misc", URL: discord.URL + "/misc"}},
		Arr:      map[string]ArrNotify{"app:lidarr": on("music"), "app:bazarr": on("subs"), "app:plex": on("plex"), "app:other": on("misc"), "app:readarr": on("misc")}})

	for _, c := range []struct{ app, body, want string }{
		{"lidarr", `{"eventType":"Grab","artist":{"name":"Low"},"albums":[{"title":"Hey What"}]}`, "announced"},
		{"Lidarr", `{"eventType":"Test"}`, "nothing to announce"},
		{"bazarr", `{"version":"1.0","title":"Bazarr","message":"English subtitles downloaded for Heat","type":"success"}`, "announced"},
		{"sabnzbd", `title=Download+done&message=Heat.1995`, "announced"},
		{"uptime", `Server is down`, "announced"},
	} {
		if res := e.AppEvent(ctx, c.app, []byte(c.body)); !strings.Contains(res, c.want) {
			t.Errorf("%s: %q, want %q", c.app, res, c.want)
		}
	}
	e.plexNotice(ctx, []byte(`{"event":"admin.database.backup","Server":{"title":"Home"}}`))
	e.plexNotice(ctx, []byte(`{"event":"library.new","Metadata":{"type":"movie","title":"Heat","year":1995}}`)) // off unless ticked
	e.plexNotice(ctx, []byte(`{"event":"media.play"}`))                                                         // announced elsewhere

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got["/music"]) + len(got["/subs"]) + len(got["/plex"]) + len(got["/misc"])
		mu.Unlock()
		if n >= 5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for path, want := range map[string]string{"/music": "Grabbed: Low: Hey What", "/subs": "Bazarr", "/plex": "Plex backed up its database", "/misc": "Download done | From uptime"} {
		if g := strings.Join(got[path], " | "); g != want {
			t.Errorf("%s got %q, want %q", path, g, want)
		}
	}
	// Readarr isn't connected, so it has no row of its own to switch on.
	names := ""
	for _, a := range e.AppSenders(ctx) {
		names += a.ID + " "
	}
	if names != "plex lidarr bazarr other " {
		t.Errorf("senders: %q", names)
	}
}

// A second Lidarr has its own row and address, and its name on its notices.
func TestCopiesReportByName(t *testing.T) {
	t.Setenv("LIDARR_2_URL", "http://hifi.example.com")
	t.Setenv("LIDARR_2_NAME", "hifi")
	t.Setenv("PROWLARR_3_URL", "http://p3.example.com")
	e, _ := deleteEngine(t, "http://127.0.0.1:1")
	e.cfg.More.LidarrURL = "http://lidarr.example.com"
	names := map[string]string{}
	for _, a := range e.AppSenders(context.Background()) {
		names[a.ID] = a.Name
	}
	for id, want := range map[string]string{"lidarr": "Lidarr", "lidarr-2": "hifi", "prowlarr-3": "Prowlarr 3", "prowlarr": "", "lidarr-3": ""} {
		if names[id] != want {
			t.Errorf("%s is called %q, want %q", id, names[id], want)
		}
	}
	n, _, ok := arrNotice(names["lidarr-2"], []byte(`{"eventType":"Grab","artist":{"name":"Low"},"albums":[{"title":"Hey What"}]}`))
	if !ok || len(n.Fields) == 0 || n.Fields[0] != [2]string{"From", "hifi"} {
		t.Errorf("the notice doesn't say where it came from: %v", n.Fields)
	}
}
