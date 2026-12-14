package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Script-only buttons reach the apps as forms they can send, or as a
// button the apps run themselves (Plex sign-in).
func TestScriptButtonsBecomeNative(t *testing.T) {
	doc := `<main>
<button id="plex-signin">Sign in with Plex</button>
<button class="ghost" id="plex-check" type="button">Check now</button>
<form method="post" action="/settings"><input name="PRIVATE_URL" value="http://x"><button type="button" class="ghost" id="test-private">Test private address</button></form>
<button id="find-apps">Find my apps</button>
<div class="row"><select id="add-kind"><option value="radarr">Radarr</option></select><input id="add-url"><button class="ghost" id="add-app" type="button">Add</button></div>
<div id="arr-hooks"><p>Checking…</p></div>
<button type="button" id="conn-all">Test all</button>
<div class="conn" data-id="sonarr-1"><b>Sonarr</b><button type="button" class="ghost conn-test">Test</button></div>
</main>`
	b, err := pageBlocks([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	s := string(raw)
	for _, want := range []string{
		`{"t":"button","text":"Sign in with Plex","act":"plex"}`,
		`"action":"/setup/plex/check","method":"post"`,
		`{"t":"button","text":"Test private address","action":"/setup/address/test","style":"ghost"}`,
		`"action":"/setup/scan","method":"post"`,
		`"type":"select","name":"kind","value":"radarr","label":"App","options":[{"value":"radarr","label":"Radarr","selected":false}]`[:60],
		`"action":"/setup/app","method":"post"`,
		`{"t":"link","text":"Check instant updates","href":"/setup/arr/hooks","style":"ghost"}`,
		`"action":"/connections/test-all","method":"post"`,
		`{"t":"field","type":"hidden","name":"id","value":"sonarr-1"}`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s\nin %s", want, s)
		}
	}
	if strings.Contains(s, "Checking…") {
		t.Error("the script's placeholder should be replaced")
	}
}

func TestFoundAppsAndHooksAsBlocks(t *testing.T) {
	found := []foundApp{
		{FoundApp: core.FoundApp{Kind: "radarr", Label: "Radarr", URL: "http://localhost:7878", KeyURL: "http://localhost:7878/settings/general", KeyHelp: "Settings, General"}},
		{FoundApp: core.FoundApp{Kind: "sonarr", Label: "Sonarr", URL: "http://localhost:8989"}, HasKey: true, KeyFrom: "config.xml"},
	}
	raw, _ := json.Marshal(foundAppBlocks(found))
	s := string(raw)
	for _, want := range []string{`"name":"kind","value":"radarr"`, `"type":"password","name":"key"`, `"name":"auto","value":"1"`, `"action":"/setup/app"`} {
		if !strings.Contains(s, want) {
			t.Errorf("found apps: missing %s in %s", want, s)
		}
	}
	if strings.Count(s, `"type":"password"`) != 1 {
		t.Error("an app whose key was found needs no key box")
	}
	raw, _ = json.Marshal(arrHookBlocks([]arrHookRow{{core.ArrHook{Instance: "sonarr", State: "off"}, "http://localhost/webhook/arr/sonarr/x"}}, "http://localhost"))
	if s := string(raw); !strings.Contains(s, `"name":"instance","value":"sonarr"`) || !strings.Contains(s, `"text":"Turn on"`) {
		t.Errorf("hooks: %s", s)
	}
	if got := connSummary([]core.ConnResult{{Status: "ok"}, {Status: "ok"}, {Status: "fail"}}); got != "2 working, 1 failing." {
		t.Errorf("summary %q", got)
	}
}

func TestSettingsFilterAndCopyAsBlocks(t *testing.T) {
	doc := `<main><h1>Settings</h1>
<section id="apps"><p>Connected apps up top</p></section>
<h2 id="all-settings">All settings</h2>
<div class="settings-filter"><label>For: <select id="settings-app"><option value="">Every app</option><option value="Sonarr">Sonarr</option></select></label>
<button type="button" data-filter="all">All</button><button type="button" data-filter="Essential">Essential</button></div>
<button type="button" class="ghost show-app" data-app="Sonarr">Show settings</button>
<form method="post" action="/settings">
<details class="panel"><summary>General</summary><table><tr data-level="Essential" data-app=""><td>Keep me</td></tr><tr data-level="Advanced" data-app=""><td>Drop me</td></tr></table></details>
<details class="panel"><summary>Sonarr</summary><table><tr data-level="Advanced" data-app="Sonarr"><td>Drop too</td></tr></table></details>
</form>
<p><code id="feed">http://localhost/cal.ics</code> <button type="button" onclick="navigator.clipboard && navigator.clipboard.writeText(document.getElementById('feed').textContent)">Copy</button></p>
</main>`
	b, err := pageBlocksFiltered([]byte(doc), blocksFilter{Level: "Essential"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	s := string(raw)
	for _, want := range []string{`"action":"/settings","method":"get"`, `"name":"level","value":"Essential"`, `"href":"/settings?app=Sonarr"`,
		`Keep me`, `{"t":"button","text":"Copy","value":"http://localhost/cal.ics","style":"ghost","act":"copy"}`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s\nin %s", want, s)
		}
	}
	if !strings.HasPrefix(s, `[{"t":"h","level":1,"text":"Settings"},{"t":"h","level":2,"text":"All settings"`) {
		t.Errorf("a filtered page should start at the settings: %.200s", s)
	}
	for _, gone := range []string{"Drop me", "Drop too", `"Sonarr","open"`, "Connected apps up top"} {
		if strings.Contains(s, gone) {
			t.Errorf("%s should be filtered out: %s", gone, s)
		}
	}
}

func TestAppearanceAndHomeActions(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook-secret-token", SessionTTL: time.Hour, WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	s := New(cfg, st, eng, log)
	c := newClient(t, s.Handler(), "10.0.4.12")
	app := map[string]string{"Accept": "application/json", "X-View": "blocks", "Content-Type": "application/x-www-form-urlencoded"}

	w := c.do("GET", "/appearance", nil, app)
	if !strings.Contains(w.Body.String(), `"name":"preset"`) || !strings.Contains(w.Body.String(), `"href":"/appearance/export"`) {
		t.Fatalf("appearance blocks: %.400s", w.Body.String())
	}
	w = c.do("POST", "/appearance/look", strings.NewReader("preset=1"), app)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("preset: %d %s", w.Code, w.Body.String())
	}
	if got, _, _ := s.themeNow(context.Background()); got.Name != themePresets()[1].Name {
		t.Errorf("preset not saved: %+v", got)
	}
	w = c.do("GET", "/appearance/export", nil, nil)
	if !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(w.Body.String(), themePresets()[1].Name) {
		t.Errorf("export: %v %s", w.Header(), w.Body.String())
	}
	if w = c.do("POST", "/appearance/look", strings.NewReader("preset=9999"), app); !strings.Contains(w.Body.String(), `"ok":false`) {
		t.Errorf("bad preset: %s", w.Body.String())
	}
	c.do("POST", "/appearance/look", strings.NewReader("reset=1"), app)
	if got, _, _ := s.themeNow(context.Background()); got.Name != "" {
		t.Errorf("reset: %+v", got)
	}

	w = c.do("GET", "/home/customize", nil, app)
	if !strings.Contains(w.Body.String(), `"name":"do","value":"up"`) {
		t.Fatalf("customize: %.300s", w.Body.String())
	}
	c.do("POST", "/home/card", strings.NewReader("id=next&do=up"), app)
	c.do("POST", "/home/card", strings.NewReader("id=pick&do=show"), app)
	layout := s.homeLayout(context.Background(), "")
	if layout[0].ID != "next" || layout[1].ID != "now" {
		t.Errorf("up: %v %v", layout[0].ID, layout[1].ID)
	}
	for k, h := range layout {
		if h.ID == "pick" && (h.Hidden || layout[k-1].Hidden) {
			t.Errorf("added card should be shown after the shown ones: %+v", layout)
		}
	}
	if w = c.do("POST", "/home/layout/reset", strings.NewReader(""), app); !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Errorf("reset home: %s", w.Body.String())
	}
}
