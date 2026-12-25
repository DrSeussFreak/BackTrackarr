package core

import (
	"context"
	"encoding/json"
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

const oldImg, newImg = "sha256:1111", "sha256:2222"

// updStand is a pretend Sonarr and a pretend Portainer that runs it.
type updStand struct {
	mu                               sync.Mutex
	queue, commands, updates         string
	image, registry, version         string
	containers                       string
	backup                           string // what the backup ends as
	recreateFails, neverBack, pulled bool
	calls                            []string
	sonarr, port                     *httptest.Server
}

func (s *updStand) did(what string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		if strings.Contains(c, what) {
			n++
		}
	}
	return n
}

func (s *updStand) set(fn func()) { s.mu.Lock(); fn(); s.mu.Unlock() }

func newUpdStand(t *testing.T) (*updStand, *Engine) {
	t.Helper()
	s := &updStand{queue: `{"records":[]}`, commands: `[]`, image: oldImg, registry: newImg, version: "4.0.1", backup: "completed",
		updates: `[{"version":"4.0.2","installed":false,"latest":true},{"version":"4.0.1","installed":true}]`}
	s.sonarr = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, "app "+r.Method+" "+r.URL.Path)
		if r.Header.Get("X-Api-Key") != "k" {
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/system/status":
			if s.neverBack && s.image == newImg {
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, `{"version":"`+s.version+`"}`)
		case "GET /api/v3/update":
			io.WriteString(w, s.updates)
		case "GET /api/v3/queue":
			io.WriteString(w, s.queue)
		case "GET /api/v3/command":
			io.WriteString(w, s.commands)
		case "POST /api/v3/command":
			b, _ := io.ReadAll(r.Body)
			s.calls = append(s.calls, "command "+string(b))
			io.WriteString(w, `{"id":9,"status":"queued"}`)
		case "GET /api/v3/command/9":
			io.WriteString(w, `{"id":9,"status":"`+s.backup+`"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(s.sonarr.Close)
	_, port, _ := strings.Cut(strings.TrimPrefix(s.sonarr.URL, "http://"), ":")
	s.containers = `[{"Id":"abc","Names":["/sonarr"],"Image":"lscr.io/linuxserver/sonarr:latest","Ports":[{"PublicPort":` + port + `}],"HostConfig":{"NetworkMode":"media"}},
		{"Id":"zzz","Names":["/radarr"],"Image":"lscr.io/linuxserver/radarr:latest","Ports":[{"PublicPort":7878}],"HostConfig":{"NetworkMode":"media"}}]`
	s.port = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, "portainer "+r.Method+" "+r.URL.Path)
		if r.Header.Get("X-API-Key") != "token" {
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/endpoints":
			io.WriteString(w, `[{"Id":2,"Name":"media-1","Type":2,"URL":"tcp://192.0.2.1:9001"},{"Id":3,"Name":"kube","Type":5}]`)
		case "GET /api/endpoints/2/docker/containers/json":
			io.WriteString(w, s.containers)
		case "GET /api/endpoints/2/docker/containers/abc/json":
			io.WriteString(w, `{"Image":"sha256:local","Config":{"Image":"lscr.io/linuxserver/sonarr:latest"}}`)
		case "GET /api/endpoints/2/docker/images/sha256:local/json":
			io.WriteString(w, `{"RepoDigests":["lscr.io/linuxserver/sonarr@`+s.image+`"]}`)
		case "GET /api/endpoints/2/docker/distribution/lscr.io/linuxserver/sonarr:latest/json":
			io.WriteString(w, `{"Descriptor":{"digest":"`+s.registry+`"}}`)
		case "POST /api/endpoints/2/docker/images/create":
			s.pulled = true
			io.WriteString(w, `{"status":"Pull complete"}`)
		case "GET /api/endpoints/2/docker/images/lscr.io/linuxserver/sonarr:latest/json":
			io.WriteString(w, `{"RepoDigests":["lscr.io/linuxserver/sonarr@`+s.registry+`"]}`)
		case "POST /api/docker/2/containers/abc/recreate":
			var in struct{ PullImage bool }
			if json.NewDecoder(r.Body).Decode(&in); in.PullImage || !s.pulled || s.recreateFails {
				w.WriteHeader(500)
				io.WriteString(w, `{"message":"Error recreating container","details":"create container error"}`)
				return
			}
			s.image, s.version = s.registry, "4.0.2"
			s.updates = `[{"version":"4.0.2","installed":true}]`
			io.WriteString(w, `{"Id":"def"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(s.port.Close)
	for k, v := range map[string]string{"SONARR_URL": s.sonarr.URL, "SONARR_API_KEY": "k", "PORTAINER_URL": s.port.URL, "PORTAINER_API_KEY": "token"} {
		t.Setenv(k, v)
	}
	noRegistry(t)
	poll, back := appUpdatePoll, appReturnWait
	appUpdatePoll, appReturnWait = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { appUpdatePoll, appReturnWait = poll, back })
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return s, New(context.Background(), &config.Config{}, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func one(t *testing.T, e *Engine) AppUpdate {
	t.Helper()
	return named(t, e, "SONARR")
}

func named(t *testing.T, e *Engine, slot string) AppUpdate {
	t.Helper()
	for _, u := range e.AppUpdates(context.Background()) {
		if u.Slot == slot {
			return u
		}
	}
	t.Fatalf("no %s in %+v", slot, e.AppUpdates(context.Background()))
	return AppUpdate{}
}

func check(t *testing.T, e *Engine) AppUpdate {
	t.Helper()
	if err := e.CheckAppUpdates(context.Background()); err != nil {
		t.Fatal(err)
	}
	return one(t, e)
}

func TestUpdateAsksFirst(t *testing.T) {
	s, e := newUpdStand(t)
	ctx := context.Background()
	if u := one(t, e); u.Mode != UpdateAuto {
		t.Fatalf("not automatic to begin with: %+v", u)
	}
	e.SetAppUpdate(ctx, "SONARR", AppUpdateChoice{Mode: UpdateAsk})
	u := check(t, e)
	if u.Mode != UpdateAsk || !u.Ready() || u.Offered != "4.0.2" || u.Version != "4.0.1" || u.Where != "sonarr on media-1" || u.Problem != "" {
		t.Fatalf("%+v", u)
	}
	e.runAppUpdates(ctx)
	if s.did("recreate") != 0 {
		t.Fatal("updated without a yes")
	}
	e.editUpdate(ctx, "SONARR", func(u *AppUpdate) { u.Approved = u.Digest })
	e.runAppUpdates(ctx)
	u = one(t, e)
	if s.did("recreate") != 1 || s.did(`"name":"Backup"`) != 1 || u.Ready() || u.Version != "4.0.2" || u.LastBad || !strings.Contains(u.LastText, "from 4.0.1 to 4.0.2") {
		t.Fatalf("%+v %v", u, s.calls)
	}
	e.runAppUpdates(ctx)
	if s.did("recreate") != 1 {
		t.Fatal("updated twice")
	}
}

func TestUpdateApprove(t *testing.T) {
	s, e := newUpdStand(t)
	ctx := context.Background()
	if e.ApproveUpdate(ctx, "SONARR", true) == nil {
		t.Fatal("approved with nothing ready")
	}
	e.SetAppUpdate(ctx, "SONARR", AppUpdateChoice{Mode: UpdateAsk})
	check(t, e)
	s.set(func() { s.queue = `{"records":[{"status":"downloading","trackedDownloadState":"downloading"}]}` })
	if err := e.ApproveUpdate(ctx, "SONARR", true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 500 && one(t, e).Waiting == ""; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if u := one(t, e); u.Waiting != "for 1 download to finish" || s.did("recreate") != 0 {
		t.Fatalf("%+v", u)
	}
	if err := e.ApproveUpdate(ctx, "SONARR", false); err != nil || one(t, e).Approved != "" {
		t.Fatal("not cancelled", err)
	}
	s.set(func() { s.queue = `{"records":[]}` })
	e.updRun.Lock() // the background round has ended
	e.updRun.Unlock()
	e.runAppUpdates(ctx)
	if s.did("recreate") != 0 {
		t.Fatal("updated after Cancel")
	}
}

func TestUpdateAutomatic(t *testing.T) {
	s, e := newUpdStand(t)
	ctx := context.Background()
	if err := e.SetAppUpdate(ctx, "SONARR", AppUpdateChoice{Mode: UpdateAuto}); err != nil {
		t.Fatal(err)
	}
	// Only the container is newer, not Sonarr: automatic leaves it.
	s.set(func() { s.updates = `[{"version":"4.0.1","installed":true}]` })
	check(t, e)
	e.runAppUpdates(ctx)
	if s.did("recreate") != 0 {
		t.Fatal("updated with no new version")
	}
	s.set(func() { s.updates = `[{"version":"4.0.2","installed":false}]` })
	check(t, e)
	for what, busy := range map[string]func(){
		"importing": func() { s.queue = `{"records":[{"status":"completed","trackedDownloadState":"importing"}]}` },
		"task":      func() { s.queue, s.commands = `{"records":[]}`, `[{"name":"RefreshSeries","status":"started"}]` },
	} {
		s.set(busy)
		e.runAppUpdates(ctx)
		if s.did("recreate") != 0 || one(t, e).Waiting == "" {
			t.Fatal("updated while busy:", what)
		}
	}
	// A stuck download doesn't hold it for ever.
	s.set(func() {
		s.commands, s.queue = `[]`, `{"records":[{"status":"warning","trackedDownloadState":"importBlocked"}]}`
	})
	e.runAppUpdates(ctx)
	if s.did("recreate") != 1 {
		t.Fatalf("not updated: %+v", one(t, e))
	}
}

func TestUpdateFailures(t *testing.T) {
	for name, c := range map[string]struct {
		set      func(*updStand)
		recreate int
		says     string
	}{
		"backup":     {func(s *updStand) { s.backup = "failed" }, 0, "couldn't be backed up first"},
		"recreate":   {func(s *updStand) { s.recreateFails = true }, 1, "create container error"},
		"never back": {func(s *updStand) { s.neverBack = true }, 1, "hasn't answered since"},
	} {
		t.Run(name, func(t *testing.T) {
			s, e := newUpdStand(t)
			ctx := context.Background()
			s.set(func() { c.set(s) })
			e.SetAppUpdate(ctx, "SONARR", AppUpdateChoice{Mode: UpdateAuto})
			check(t, e)
			e.runAppUpdates(ctx)
			e.runAppUpdates(ctx) // must not try the same one again
			if u := one(t, e); !u.LastBad || !strings.Contains(u.LastText, c.says) || s.did("recreate") != c.recreate {
				t.Fatalf("%+v %d", u, s.did("recreate"))
			}
		})
	}
}

func TestUpdateOffAndStale(t *testing.T) {
	s, e := newUpdStand(t)
	ctx := context.Background()
	check(t, e)
	// Updated by hand meanwhile: nothing is left to do.
	e.editUpdate(ctx, "SONARR", func(u *AppUpdate) { u.Approved = u.Digest })
	s.set(func() { s.image = newImg })
	e.runAppUpdates(ctx)
	if s.did("recreate") != 0 || one(t, e).Ready() {
		t.Fatalf("%+v", one(t, e))
	}
	// Off still shows what is out, but can't be updated.
	s.set(func() { s.registry = "sha256:3333" })
	e.SetAppUpdate(ctx, "SONARR", AppUpdateChoice{Mode: UpdateOff})
	if u := check(t, e); !u.Ready() || u.CanUpdate() || e.ApproveUpdate(ctx, "SONARR", true) == nil {
		t.Fatalf("Off could be updated: %+v", u)
	}
}

func TestUpdateSharedNetwork(t *testing.T) {
	s, e := newUpdStand(t)
	s.set(func() {
		s.containers = strings.Replace(s.containers, `"Ports":[{"PublicPort":7878}],"HostConfig":{"NetworkMode":"media"}`, `"HostConfig":{"NetworkMode":"container:abc"}`, 1)
	})
	if u := check(t, e); u.CanUpdate() || !strings.Contains(u.ByHand, "radarr uses its network") {
		t.Fatalf("%+v", u)
	}
}

func TestMatchContainer(t *testing.T) {
	c := func(env int, host, name, image, network string, ports ...int) runningContainer {
		return runningContainer{Env: env, EnvHost: host, ID: name, Name: name, Image: image, Network: network, Ports: ports}
	}
	all := []runningContainer{
		c(1, "192.0.2.1", "radarr", "linuxserver/radarr", "media", 7878),
		c(1, "192.0.2.1", "radarr2", "linuxserver/radarr", "media", 7879),
		c(2, "192.0.2.2", "movies", "linuxserver/radarr", "media", 7878),
		c(1, "192.0.2.1", "sonarr", "linuxserver/sonarr", "host"),
	}
	for _, x := range []struct {
		kind, url string
		alone     bool
		want      string
	}{
		{"radarr", "http://192.0.2.1:7878", false, "radarr"},
		{"radarr", "http://192.0.2.2:7878", false, "movies"},
		{"radarr", "http://radarr2:7878", false, "radarr2"},
		{"radarr", "http://media.example.com:7878", false, ""}, // two fit: ask
		{"radarr", "https://radarr.example.com", true, ""},     // three fit: ask
		{"sonarr", "https://sonarr.example.com", true, "sonarr"},
		{"lidarr", "http://192.0.2.1:8686", true, ""},
	} {
		got, _ := matchContainer(updApp{kind: x.kind, url: x.url}, x.alone, all)
		name := ""
		if got != nil {
			name = got.Name
		}
		if name != x.want {
			t.Errorf("%s %s: got %q, want %q", x.kind, x.url, name, x.want)
		}
	}
}

// Portainer's own certificate is refused until trusted, and then only that one.
func TestPortainerCert(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `[]`) }))
	defer srv.Close()
	srv.Config.ErrorLog = slog.NewLogLogger(slog.NewTextHandler(io.Discard, nil), slog.LevelError)
	ctx := context.Background()
	_, _, err := newPortainer(srv.URL, "k", "").containers(ctx)
	own, ok := err.(*ErrOwnCert)
	if !ok || len(own.Fingerprint) != 64 {
		t.Fatal(err)
	}
	if _, _, err := newPortainer(srv.URL, "k", own.Fingerprint).containers(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := newPortainer(srv.URL, "k", strings.Repeat("0", 64)).containers(ctx); err == nil {
		t.Fatal("accepted another certificate")
	}
}

// The token never follows a redirect to another address.
func TestPortainerRedirect(t *testing.T) {
	leaked := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked = true }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer srv.Close()
	if _, _, err := newPortainer(srv.URL, "k", "").containers(context.Background()); err == nil || leaked {
		t.Fatal("followed the redirect", err)
	}
}

// With nothing set up but a channel, an update ready, applied and failed are
// each announced, once.
func TestUpdateNotices(t *testing.T) {
	for name, c := range map[string]struct {
		mode  string
		fails bool
		want  []string
	}{
		"ask":  {UpdateAsk, false, []string{"has an update", "Nothing changes until you press Update"}},
		"auto": {UpdateAuto, false, []string{"has an update", "It updates by itself", "was updated", "from 4.0.1 to 4.0.2"}},
		"fail": {UpdateAuto, true, []string{"has an update", "wasn't updated", "create container error"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, e := newUpdStand(t)
			var mu sync.Mutex
			got := ""
			discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				got += string(b)
				mu.Unlock()
				w.WriteHeader(204)
			}))
			defer discord.Close()
			allowed := webhookAllowed
			webhookAllowed = func(string) bool { return true }
			t.Cleanup(func() { webhookAllowed = allowed })
			ctx := context.Background()
			if err := e.SetNotifySettings(ctx, NotifySettings{Channels: []NotifyChannel{{ID: "c1", Name: "one", URL: discord.URL}}}); err != nil {
				t.Fatal(err)
			}
			s.set(func() { s.recreateFails = c.fails })
			e.SetAppUpdate(ctx, "SONARR", AppUpdateChoice{Mode: c.mode})
			check(t, e)
			check(t, e) // the same update isn't announced again
			e.runAppUpdates(ctx)
			seen := func() string { mu.Lock(); defer mu.Unlock(); return got }
			for i := 0; i < 300 && !strings.Contains(seen(), c.want[len(c.want)-1]); i++ {
				time.Sleep(10 * time.Millisecond)
			}
			for _, w := range c.want {
				if !strings.Contains(seen(), w) {
					t.Errorf("no %q in %s", w, seen())
				}
			}
			if strings.Count(seen(), "has an update") != 1 {
				t.Errorf("announced more than once: %s", seen())
			}
		})
	}
}

func TestTryPortainer(t *testing.T) {
	_, e := newUpdStand(t)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>hello") }))
	defer page.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, x := range [][3]string{
		{config.Value("PORTAINER_URL"), "token", ""},
		{config.Value("PORTAINER_URL"), "wrong", "didn't accept the access token"},
		{page.URL, "token", "isn't Portainer"},
		{gone.URL, "token", "nothing answered at"},
	} {
		err := e.TryPortainer(context.Background(), x[0], x[1])
		if x[2] == "" && err != nil || x[2] != "" && (err == nil || !strings.Contains(err.Error(), x[2])) {
			t.Errorf("%v: %v", x, err)
		}
	}
}

type wrapped struct{ http.RoundTripper }

// The running app wraps http.DefaultTransport; that must not matter here.
func TestPortainerWrappedTransport(t *testing.T) {
	was := http.DefaultTransport
	http.DefaultTransport = wrapped{was}
	defer func() { http.DefaultTransport = was }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `[]`) }))
	defer srv.Close()
	if _, _, err := newPortainer(srv.URL, "k", "").containers(context.Background()); err != nil {
		t.Fatal(err)
	}
}
