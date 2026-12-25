package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The App updates page: how to connect Portainer, then a choice per app that
// is kept, and an Update button only when something is ready.
func TestAppUpdatesPage(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/system/status":
			io.WriteString(w, `{"version":"5.1"}`)
		case "/api/v3/update":
			io.WriteString(w, `[{"version":"5.2","installed":false}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer app.Close()
	port := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/api/system/version":
			io.WriteString(w, `{"ServerVersion":"2.33.1","UpdateAvailable":true,"LatestVersion":"2.33.5"}`)
		case p == "/api/endpoints":
			io.WriteString(w, `[{"Id":1,"Name":"media","Type":1,"URL":"unix:///var/run/docker.sock"}]`)
		case strings.HasSuffix(p, "/containers/json"):
			io.WriteString(w, `[{"Id":"abc","Names":["/radarr"],"Image":"localhost:1/linuxserver/radarr"}]`)
		case strings.HasSuffix(p, "/containers/abc/json"):
			io.WriteString(w, `{"Image":"sha256:x","Config":{"Image":"localhost:1/linuxserver/radarr"}}`)
		case strings.Contains(p, "/images/"):
			io.WriteString(w, `{"RepoDigests":["linuxserver/radarr@sha256:old"]}`)
		case strings.Contains(p, "/distribution/"):
			io.WriteString(w, `{"Descriptor":{"digest":"sha256:new"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer port.Close()
	t.Setenv("RADARR_URL", app.URL)
	t.Setenv("RADARR_API_KEY", "app-secret")
	cfg := &config.Config{WebhookToken: "hook"}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")

	if page := c.get("/updates").Body.String(); !strings.Contains(page, "Connect Portainer first") {
		t.Fatal("no steps for connecting Portainer")
	}
	// The boxes are on the page. An address that isn't Portainer is refused.
	if page := c.get("/updates").Body.String(); !strings.Contains(page, `action="/updates/connect"`) {
		t.Fatal("no boxes for connecting Portainer")
	}
	c.form("/updates/connect", url.Values{"address": {app.URL}, "token": {"port-secret"}})
	if eng.PortainerSet() {
		t.Fatal("saved an address that isn't Portainer")
	}
	defer config.SetOverrides(nil)
	c.form("/updates/connect", url.Values{"address": {port.URL + "/#!/home"}, "token": {"port-secret"}})
	if !eng.PortainerSet() || config.Value("PORTAINER_URL") != port.URL {
		t.Fatalf("not connected: %q", config.Value("PORTAINER_URL"))
	}
	if w := c.form("/updates/check", url.Values{}); w.Code != 303 {
		t.Fatal(w.Code)
	}
	for i := 0; i < 500 && (eng.UpdateCheckState().Running || len(eng.PortainerParts(context.Background())) == 0); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	page := c.get("/updates").Body.String()
	for _, want := range []string{"5.2", "radarr", `value="auto" selected`, ">Update</button>", "Portainer server", "2.33.5"} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %q in %s", want, page)
		}
	}
	if strings.Contains(page, "secret") {
		t.Fatal("a key is on the page")
	}
	c.form("/updates/app", url.Values{"slot": {"RADARR"}, "mode": {"off"}})
	if page := c.get("/updates").Body.String(); !strings.Contains(page, `value="off" selected`) || strings.Contains(page, ">Update</button>") {
		t.Fatal("Off not kept, or still offers Update")
	}
	if l := eng.AppUpdates(context.Background()); l[0].Mode != core.UpdateOff {
		t.Fatalf("%+v", l)
	}
}

// The list goes by server, whatever is ready, and a stack goes by its own name.
func TestUpdatesByServer(t *testing.T) {
	row := func(server, stack, name, group string) updateRow {
		u := core.AppUpdate{Server: server, Name: name, Stack: stack, Kind: "container"}
		if stack != "" {
			u.Kind = "stack"
		}
		return updateRow{UpdateUnit: core.UpdateUnit{AppUpdate: u}, Group: group}
	}
	l := byServer([]updateRow{row("D-MGMT-01", "z", "z", "ready"), row("", "", "Lost", "other"), row("d-media-02", "b", "App", "ok"), row("D-Media-01", "", "tool", "ok"), row("D-Media-01", "films", "Radarr", "ready")})
	var got []string
	for _, s := range l {
		for _, r := range s.Rows {
			got = append(got, s.Name+":"+r.Title()+":"+r.AppLine())
		}
	}
	if want := "D-Media-01:films:Radarr D-Media-01:tool: d-media-02:b:App D-MGMT-01:z: :Lost:"; strings.Join(got, " ") != want {
		t.Errorf("got %s\nwant %s", strings.Join(got, " "), want)
	}
	if l[0].Stacks != 1 || l[0].Alone != 1 || l[0].Ready != 1 {
		t.Errorf("%+v", l[0])
	}
}

// The page asks once about what was set to ask or off before automatic was
// normal, and a database's backup can be downloaded there.
func TestUpdatesSwitchAndBackups(t *testing.T) {
	port := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/api/endpoints":
			io.WriteString(w, `[{"Id":1,"Name":"media","Type":1,"URL":"unix:///x"}]`)
		case strings.HasSuffix(p, "/containers/json"):
			io.WriteString(w, `[{"Id":"abc","Names":["/tool"],"Image":"localhost:1/x/tool"},{"Id":"abc","Names":["/other"],"Image":"localhost:1/x/tool"}]`)
		case strings.HasSuffix(p, "/containers/abc/json"):
			io.WriteString(w, `{"Image":"sha256:x","Config":{"Image":"localhost:1/x/tool"}}`)
		case strings.Contains(p, "/images/"):
			io.WriteString(w, `{"RepoDigests":["x/tool@sha256:same"]}`)
		case strings.Contains(p, "/distribution/"):
			io.WriteString(w, `{"Descriptor":{"digest":"sha256:same"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer port.Close()
	t.Setenv("PORTAINER_URL", port.URL)
	t.Setenv("PORTAINER_API_KEY", "token")
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetKV(ctx, "appupdates|settings", `{"1/tool":{"mode":"off"}}`); err != nil {
		t.Fatal(err)
	}
	name := "media.notes_db-20260102-030405.sql.gz"
	if err := st.WritePrivateFile(filepath.Join(st.BackupsDir(), "databases", name), func(w io.Writer) error { _, err := io.WriteString(w, "zipped"); return err }); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{WebhookToken: "hook"}
	eng := core.New(ctx, cfg, st, nil, nil, log)
	if err := eng.CheckAppUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	page := c.get("/updates").Body.String()
	for _, want := range []string{"Let these update by themselves too?", `name="slot" value="1/tool"`, "media.notes_db", `value="auto" selected`} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if w := c.get("/updates/backup?file=" + name); w.Body.String() != "zipped" || !strings.Contains(w.Header().Get("Content-Disposition"), name) {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
	if w := c.get("/updates/backup?file=" + url.QueryEscape("../../backtrackarr.db")); w.Code != 404 {
		t.Errorf("another file: %d", w.Code)
	}
	if w := c.form("/updates/app", url.Values{"slot": {"1/tool"}}); w.Code != 400 {
		t.Errorf("no choice was taken for one: %d", w.Code)
	}
	c.form("/updates/switch", url.Values{"answer": {"auto"}, "slot": {"1/tool"}})
	if page = c.get("/updates").Body.String(); strings.Contains(page, "Let these update") || strings.Contains(page, `value="off" selected`) {
		t.Error("still asks, or wasn't switched")
	}
}

// Update pressed while Portainer is still being looked at says so, instead of
// that nothing is ready; once the look is done, the usual answer is back.
func TestUpdateWhileChecking(t *testing.T) {
	looking, done := make(chan struct{}), make(chan struct{})
	port := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/api/endpoints":
			io.WriteString(w, `[{"Id":1,"Name":"media","Type":1,"URL":"unix:///x"}]`)
		case strings.HasSuffix(p, "/containers/json"):
			io.WriteString(w, `[{"Id":"abc","Names":["/tool"],"Image":"localhost:1/x/tool"}]`)
		case strings.HasSuffix(p, "/containers/abc/json"):
			io.WriteString(w, `{"Image":"sha256:x","Config":{"Image":"localhost:1/x/tool"}}`)
		case strings.Contains(p, "/images/"):
			io.WriteString(w, `{"RepoDigests":["x/tool@sha256:same"]}`)
		case strings.Contains(p, "/distribution/"):
			select {
			case looking <- struct{}{}:
				<-done
			default:
			}
			io.WriteString(w, `{"Descriptor":{"digest":"sha256:same"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer port.Close()
	t.Setenv("PORTAINER_URL", port.URL)
	t.Setenv("PORTAINER_API_KEY", "token")
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{WebhookToken: "hook"}
	eng := core.New(ctx, cfg, st, nil, nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.9")
	says := func(form url.Values, want string) {
		t.Helper()
		c.form("/updates/go", form)
		if page := c.get("/updates").Body.String(); !strings.Contains(page, want) {
			t.Errorf("%v: missing %q", form, want)
		}
	}
	ended := make(chan error, 1)
	go func() { ended <- eng.CheckAppUpdates(ctx) }()
	select {
	case <-looking:
	case err := <-ended:
		t.Fatalf("the check ended early: %v", err)
	}
	says(url.Values{"slot": {"1/tool"}}, "Still checking for updates")
	says(url.Values{"all": {"1"}}, "Still checking for updates")
	close(done)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	says(url.Values{"slot": {"1/tool"}}, "there is no update ready for")
	says(url.Values{"all": {"1"}}, "Nothing is ready to update.")
}
