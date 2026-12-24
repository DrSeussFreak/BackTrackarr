package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// noRegistry keeps tests off the internet.
func noRegistry(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	was := registryBase
	registryBase = func(string) string { return srv.URL }
	t.Cleanup(func() { registryBase = was; srv.Close() })
}

// box is a container in the pretend Portainer; its image is newer in the
// registry while old is true.
type box struct {
	image, state, status, extra string
	old                         bool
}

type dock struct {
	mu        sync.Mutex
	boxes     map[string]*box
	recreated []string
	hangUp    bool // drops the connection, but finishes the swap
	noSwap    bool // says it worked, and changed nothing
	after     string
	server    string
}

func (d *dock) set(fn func()) { d.mu.Lock(); fn(); d.mu.Unlock() }

func (d *dock) swaps() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.recreated, " ")
}

func newDock(t *testing.T, boxes map[string]*box) (*dock, *Engine) {
	t.Helper()
	d := &dock{boxes: boxes, server: `{"ServerVersion":"2.33.1","UpdateAvailable":true,"LatestVersion":"2.33.5"}`}
	settings := func(version string) string {
		return `{"architecture":"amd64","os":"linux","created":"2026-01-02T03:04:05Z","config":{"Labels":{"org.opencontainers.image.version":"` + version + `"}}}`
	}
	port := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		p := r.URL.Path
		part := strings.Split(p, "/")
		switch {
		case p == "/api/endpoints":
			io.WriteString(w, `[{"Id":1,"Name":"main","Type":1,"URL":"unix:///x"},{"Id":2,"Name":"media","Type":2,"Agent":{"Version":"2.33.0"}},{"Id":3,"Name":"away","Type":2,"Status":2,"Agent":{"Version":"2.33.1"}}]`)
		case p == "/api/system/version":
			io.WriteString(w, d.server)
		case p == "/api/endpoints/2/docker/containers/json":
			var l []string
			for n, b := range d.boxes {
				l = append(l, fmt.Sprintf(`{"Id":%q,"Names":["/%s"],"Image":%q,"State":%q,"Status":%q%s}`, n, n, b.image, b.state, b.status, b.extra))
			}
			io.WriteString(w, "["+strings.Join(l, ",")+"]")
		case p == "/api/endpoints/1/docker/containers/json":
			io.WriteString(w, `[]`)
		case strings.HasPrefix(p, "/api/endpoints/2/docker/containers/"):
			b := d.boxes[part[6]]
			fmt.Fprintf(w, `{"Image":%q,"Config":{"Image":%q}}`, part[6], b.image)
		case strings.HasPrefix(p, "/api/endpoints/2/docker/images/"):
			b := d.boxes[part[6]]
			digest, version := "sha256:new", "2.0"
			if b.old {
				digest, version = "sha256:old", "1.0"
			}
			io.WriteString(w, `{"RepoDigests":["x@`+digest+`"],`+settings(version)[1:])
		case strings.Contains(p, "/docker/distribution/"):
			io.WriteString(w, `{"Descriptor":{"digest":"sha256:new"}}`)
		case strings.HasSuffix(p, "/recreate"):
			n := part[5]
			d.recreated = append(d.recreated, n)
			if !d.noSwap {
				d.boxes[n].old = false
			}
			if d.after != "" {
				d.boxes[n].status = d.after
			}
			if d.hangUp {
				panic(http.ErrAbortHandler)
			}
			io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(port.Close)
	reg := httptest.NewServer(nil)
	reg.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/token":
			if r.URL.Query().Get("scope") == "" {
				t.Error("no scope asked for")
			}
			io.WriteString(w, `{"token":"pass"}`)
		case r.Header.Get("Authorization") != "Bearer pass":
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+reg.URL+`/token",service="reg"`)
			w.WriteHeader(401)
		case strings.HasSuffix(p, "/manifests/sha256:new"):
			io.WriteString(w, `{"manifests":[{"digest":"sha256:arm","platform":{"architecture":"arm64","os":"linux"}},{"digest":"sha256:amd","platform":{"architecture":"amd64","os":"linux"}}]}`)
		case strings.HasSuffix(p, "/manifests/sha256:amd"):
			io.WriteString(w, `{"config":{"digest":"sha256:cfg"}}`)
		case strings.HasSuffix(p, "/blobs/sha256:cfg"):
			io.WriteString(w, settings("2.0"))
		default:
			http.NotFound(w, r)
		}
	})
	t.Cleanup(reg.Close)
	was := registryBase
	registryBase = func(string) string { return reg.URL }
	t.Setenv("PORTAINER_URL", port.URL)
	t.Setenv("PORTAINER_API_KEY", "token")
	poll, back := appUpdatePoll, appReturnWait
	appUpdatePoll, appReturnWait = time.Millisecond, 80*time.Millisecond
	t.Cleanup(func() { registryBase = was; appUpdatePoll, appReturnWait = poll, back })
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := New(context.Background(), &config.Config{}, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return d, e
}

func look(t *testing.T, e *Engine) {
	t.Helper()
	if err := e.CheckAppUpdates(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func approve(e *Engine, slot string) {
	e.editUpdate(context.Background(), slot, func(u *AppUpdate) { u.Approved = u.Digest })
}

// Everything in Portainer is listed, with the version it runs and the newest.
func TestEveryContainerIsListed(t *testing.T) {
	_, e := newDock(t, map[string]*box{
		"tautulli": {image: "ghcr.io/x/tautulli:latest", state: "running", old: true},
		"seerr":    {image: "x/seerr", state: "running"},
		"spare":    {image: "x/spare", state: "exited", old: true},
		"pinned":   {image: "x/pinned@sha256:abc", state: "running"},
		"db":       {image: "postgres:16", state: "running", old: true},
		"agent":    {image: "portainer/agent:latest", state: "running", old: true},
		"swarmed":  {image: "x/swarmed", state: "running", old: true, extra: `,"Labels":{"com.docker.swarm.service.id":"s"}`},
	})
	look(t, e)
	if n := len(e.AppUpdates(context.Background())); n != 7 {
		t.Fatalf("%d listed", n)
	}
	for slot, want := range map[string]struct {
		version, latest, says string
		can                   bool
	}{
		"2/tautulli": {"1.0", "2.0", "", true},
		"2/seerr":    {"2.0", "2.0", "", false},
		"2/spare":    {"1.0", "2.0", "", false}, // stopped
		"2/pinned":   {"2.0", "", "one exact build", false},
		"2/db":       {"1.0", "2.0", "Back it up", true},
		"2/agent":    {"1.0", "2.0", "Portainer's own", false},
		"2/swarmed":  {"1.0", "2.0", "Swarm", false},
	} {
		u := named(t, e, slot)
		if u.Version != want.version || u.Latest != want.latest || u.CanUpdate() != want.can || !strings.Contains(u.Problem+u.ByHand+u.AskOnly, want.says) || u.Server != "media" {
			t.Errorf("%s: %+v", slot, u)
		}
	}
	if e.SetAppUpdate(context.Background(), "2/db", AppUpdateChoice{Mode: UpdateAuto}) == nil {
		t.Error("a database was allowed to update by itself")
	}
}

func TestContainerUpdates(t *testing.T) {
	d, e := newDock(t, map[string]*box{
		"auto": {image: "x/auto", state: "running", status: "Up 2 hours", old: true},
		"ask":  {image: "x/ask", state: "running", old: true},
		"off":  {image: "x/off", state: "running", old: true},
	})
	ctx := context.Background()
	look(t, e)
	e.SetAppUpdate(ctx, "2/auto", AppUpdateChoice{Mode: UpdateAuto})
	e.SetAppUpdate(ctx, "2/off", AppUpdateChoice{Mode: UpdateOff})
	e.runAppUpdates(ctx)
	if d.swaps() != "auto" {
		t.Fatalf("updated %q", d.swaps())
	}
	if u := named(t, e, "2/auto"); u.LastText != "Updated from 1.0 to 2.0." || u.LastBad || u.Ready() || u.Swap != "" {
		t.Fatalf("%+v", u)
	}
	approve(e, "2/ask")
	e.runAppUpdates(ctx)
	look(t, e)
	e.runAppUpdates(ctx)
	if d.swaps() != "auto ask" {
		t.Fatalf("updated %q", d.swaps())
	}
}

func TestContainerUpdateEndings(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*dock)
		bad  bool
		says string
	}{
		"connection lost": {func(d *dock) { d.hangUp = true }, false, "from 1.0 to 2.0"},
		"nothing changed": {func(d *dock) { d.noSwap = true }, true, "still runs the old version"},
		"unhealthy":       {func(d *dock) { d.after = "Up 1 second (unhealthy)" }, true, "isn't healthy"},
	} {
		t.Run(name, func(t *testing.T) {
			d, e := newDock(t, map[string]*box{"app": {image: "x/app", state: "running", old: true}})
			look(t, e)
			d.set(func() { c.set(d) })
			approve(e, "2/app")
			e.runAppUpdates(context.Background())
			if u := named(t, e, "2/app"); u.LastBad != c.bad || !strings.Contains(u.LastText, c.says) {
				t.Fatalf("%+v", u)
			}
		})
	}
}

// BackTrackarr's own update ends this program: the next start says how it went.
func TestOwnUpdateIsReported(t *testing.T) {
	d, e := newDock(t, map[string]*box{"backtrackarr": {image: "x/backtrackarr", state: "running", old: true}})
	ctx := context.Background()
	look(t, e)
	if u := named(t, e, "2/backtrackarr"); u.AskOnly == "" || !u.CanUpdate() {
		t.Fatalf("%+v", u)
	}
	e.editUpdate(ctx, "2/backtrackarr", func(u *AppUpdate) { u.Swap = u.Digest })
	d.set(func() { d.boxes["backtrackarr"].old = false })
	look(t, e)
	if u := named(t, e, "2/backtrackarr"); u.LastText != "Updated to 2.0." || u.LastBad || u.Swap != "" {
		t.Fatalf("%+v", u)
	}
}

func TestPlexUpdateWaits(t *testing.T) {
	d, e := newDock(t, map[string]*box{"plex": {image: "plexinc/pms-docker", state: "running", old: true}})
	look(t, e)
	approve(e, "2/plex")
	e.runAppUpdates(context.Background()) // Plex can't say whether anyone is watching
	if u := named(t, e, "2/plex"); d.swaps() != "" || u.Waiting == "" {
		t.Fatalf("%q %+v", d.swaps(), u)
	}
}

// Portainer and its agents, by their own versions.
func TestPortainerParts(t *testing.T) {
	d, e := newDock(t, map[string]*box{})
	look(t, e)
	l := e.PortainerParts(context.Background())
	if len(l) != 4 || !l[0].Ready || l[0].Version != "2.33.1" || l[0].Latest != "2.33.5" {
		t.Fatalf("%+v", l)
	}
	if l[1].Ready || !strings.Contains(l[1].Note, "no agent") || !l[2].Ready || l[2].Version != "2.33.0" || !l[3].Ready || !strings.Contains(l[3].Note, "can't reach") {
		t.Fatalf("%+v", l)
	}
	// With the server up to date, only the agent behind it is ready.
	d.set(func() { d.server = `{"ServerVersion":"2.33.1"}` })
	look(t, e)
	if l = e.PortainerParts(context.Background()); l[0].Ready || !l[2].Ready || l[2].Latest != "2.33.1" || l[3].Ready {
		t.Fatalf("%+v", l)
	}
}

// Many updates at once share one notice.
func TestManyUpdatesOneNotice(t *testing.T) {
	var mu sync.Mutex
	var got []string
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
		w.WriteHeader(204)
	}))
	defer discord.Close()
	was := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = was })
	boxes := map[string]*box{}
	for i := range 6 {
		boxes[fmt.Sprintf("app%d", i)] = &box{image: fmt.Sprintf("x/app%d", i), state: "running", old: true}
	}
	_, e := newDock(t, boxes)
	e.SetNotifySettings(context.Background(), NotifySettings{Channels: []NotifyChannel{{ID: "c1", URL: discord.URL}}})
	look(t, e)
	look(t, e)
	n := func() int { mu.Lock(); defer mu.Unlock(); return len(got) }
	for i := 0; i < 300 && n() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || !strings.Contains(got[0], "9 updates are ready") || !strings.Contains(got[0], "app3: 1.0 to 2.0") || !strings.Contains(got[0], "Portainer server: 2.33.1 to 2.33.5") {
		t.Fatalf("%d: %v", len(got), got)
	}
}

func TestImageVersion(t *testing.T) {
	for _, x := range []struct{ ref, settings, want string }{
		{"lscr.io/linuxserver/sonarr", `{"config":{"Labels":{"org.opencontainers.image.version":"4.0.20.3014-ls10"}}}`, "4.0.20.3014"},
		{"postgres:16", `{"config":{"Env":["PATH=/x","PG_VERSION=16.16-1"]}}`, "16.16-1"},
		{"redis", `{"config":{"Env":["REDIS_VERSION=8.0"]}}`, "8.0"},
		{"x/app", `{"config":{"Labels":{"org.opencontainers.image.version":"v3.1"}}}`, "3.1"},
		{"x/app", `{"config":{"Labels":{"org.opencontainers.image.version":"24.04","org.opencontainers.image.ref.name":"ubuntu"}}}`, ""},
		{"x/app", `{"config":{"Labels":{"org.opencontainers.image.version":"main"}}}`, ""},
	} {
		var c imageConfig
		if err := json.Unmarshal([]byte(x.settings), &c); err != nil || c.version(x.ref) != x.want {
			t.Errorf("%s: %q, want %q (%v)", x.ref, c.version(x.ref), x.want, err)
		}
	}
	for ref, want := range map[string]string{"postgres:16": "registry-1.docker.io library/postgres 16", "a/b": "registry-1.docker.io a/b latest",
		"ghcr.io/a/b:1": "ghcr.io a/b 1", "localhost:5000/b": "localhost:5000 b latest"} {
		if h, r, tag := splitImage(ref); h+" "+r+" "+tag != want {
			t.Errorf("%s: %s %s %s", ref, h, r, tag)
		}
	}
	if !olderVersion("2.9.0", "2.33.1") || olderVersion("2.33.1", "2.33.1") || olderVersion("", "1") {
		t.Error("olderVersion")
	}
}
