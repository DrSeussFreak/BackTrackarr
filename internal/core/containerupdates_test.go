package core

import (
	"context"
	"encoding/base64"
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
	busy      int // refusals left from a busy registry
	why       string
	private   string // the registries in Portainer; set, every image is private
	auth      string // the sign-in named in a download
	pullSays  string
	pulled    map[string]bool
	stopFails bool // stops the old container, then fails
	stack     *dockStack
	agent     string            // the version the agent itself gives
	env       map[string]string // an image's variables, by version
	inspect   string            // more of a container's settings
	dump      string            // what a database's backup prints
	dumpCode  int               // and how it ends
	cut       bool              // the connection drops during a backup
	sickNew   bool              // a new database never answers
	execs     []string
	execSays  map[string]string
	tags      []string
}

// frame is a piece of a container's output as Docker sends it.
func frame(kind byte, s string) string {
	return string([]byte{kind, 0, 0, 0, byte(len(s) >> 24), byte(len(s) >> 16), byte(len(s) >> 8), byte(len(s))}) + s
}

// ran answers for a script run inside a container.
func (d *dock) ran(w http.ResponseWriter, r *http.Request, part []string) {
	switch p := r.URL.Path; {
	case strings.HasSuffix(p, "/exec"):
		var in struct{ Cmd, Env []string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		kind := "ping"
		if strings.Contains(in.Cmd[2], "dump") || strings.Contains(in.Cmd[2], "--rdb") {
			kind = "dump"
		}
		d.execs = append(d.execs, strings.TrimSpace(kind+" "+part[6]+" "+strings.Join(in.Env, " ")))
		io.WriteString(w, `{"Id":"`+kind+"~"+part[6]+`"}`)
	case strings.HasSuffix(p, "/start"):
		if strings.HasPrefix(part[6], "ping") {
			return
		}
		if d.cut {
			io.WriteString(w, frame(1, d.dump)[:12])
			return
		}
		if d.dumpCode != 0 {
			io.WriteString(w, frame(2, "warming up\npg_dumpall: error: no such role\n"))
			return
		}
		io.WriteString(w, frame(1, d.dump[:len(d.dump)/2])+frame(2, "a note")+frame(1, d.dump[len(d.dump)/2:]))
	default:
		kind, name, _ := strings.Cut(part[6], "~")
		code := d.dumpCode
		if kind == "ping" {
			code = 0
			if d.sickNew && !d.boxes[name].old {
				code = 2
			}
		}
		fmt.Fprintf(w, `{"Running":false,"ExitCode":%d}`, code)
	}
}

// A registry that is busy for a moment is asked again; one whose allowance is spent isn't.
func TestBusyRegistry(t *testing.T) {
	old := busyWaits
	busyWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { busyWaits = old })
	for _, c := range []struct {
		busy    int
		why     string
		problem string
		left    int
	}{
		{busy: 3},
		{busy: 9, problem: "too many requests", left: 5},
		{busy: 9, why: "toomanyrequests: You have reached your unauthenticated pull rate limit.", problem: "too many requests", left: 8},
	} {
		d, e := newDock(t, map[string]*box{"tool": {image: "ghcr.io/example/tool:latest", state: "running", old: true}})
		d.set(func() { d.busy, d.why = c.busy, c.why })
		look(t, e)
		u := e.AppUpdates(context.Background())
		if len(u) != 1 {
			t.Fatalf("%d rows", len(u))
		}
		if c.problem == "" && (u[0].Problem != "" || u[0].Digest == "") || c.problem != "" && !strings.Contains(u[0].Problem, c.problem) {
			t.Errorf("busy %d: %q, newest %q", c.busy, u[0].Problem, u[0].Digest)
		}
		d.set(func() {
			if d.busy != c.left {
				t.Errorf("busy %d: %d refusals left, want %d", c.busy, d.busy, c.left)
			}
		})
		if c.problem == "" { // the update itself waits too
			approve(e, "2/tool")
			d.set(func() { d.busy = 2 })
			e.runAppUpdates(context.Background())
			if n := named(t, e, "2/tool"); d.swaps() != "tool" || n.LastBad {
				t.Errorf("updated %q: %s", d.swaps(), n.LastText)
			}
		}
	}
}

// A private image is looked up with the sign-in saved in Portainer.
func TestPrivateImage(t *testing.T) {
	const others = `{"Id":3,"Type":6,"URL":"docker.io","Username":"me","Authentication":true},{"Id":4,"Type":3,"URL":"ghcr.io","Authentication":false},{"Id":5,"Type":3,"URL":"ghcr.io.example.com","Username":"me","Authentication":true}`
	for _, c := range []struct{ registries, says, auth, latest, problem string }{
		{registries: `[` + others + `,{"Id":7,"Type":8,"URL":"ghcr.io","Username":"other","Authentication":true},{"Id":8,"Type":8,"URL":"ghcr.io","Username":"Me","Authentication":true}]`,
			auth: `{"registryId":8} ghcr.io/me/tool latest`, latest: "3.0"},
		{registries: `[` + others + `]`, problem: "add a sign-in for ghcr.io"},
		{registries: `[{"Id":7,"Type":8,"URL":"ghcr.io","Authentication":true}]`, says: `{"error":"denied"}`,
			auth: `{"registryId":7} ghcr.io/me/tool latest`, problem: "didn't open it"},
	} {
		d, e := newDock(t, map[string]*box{"tool": {image: "ghcr.io/me/tool", state: "running", old: true}})
		d.set(func() { d.private, d.pullSays = c.registries, c.says })
		// The registry itself turns away anyone without a sign-in.
		reg := httptest.NewServer(http.NotFoundHandler())
		registryBase = func(string) string { return reg.URL }
		look(t, e)
		reg.Close()
		u := named(t, e, "2/tool")
		if u.Latest != c.latest || c.problem == "" && (u.Problem != "" || !u.Ready()) || !strings.Contains(u.Problem, c.problem) {
			t.Errorf("newest %q, problem %q", u.Latest, u.Problem)
		}
		d.set(func() {
			if d.auth != c.auth || len(d.recreated) != 0 {
				t.Errorf("signed in with %q, updated %v", d.auth, d.recreated)
			}
		})
	}
}

// An app is only restarted once its new image is really on the server, and is
// started again when Portainer stops it and then fails.
func TestUpdateGetsTheNewImage(t *testing.T) {
	old := busyWaits
	busyWaits = []time.Duration{time.Millisecond}
	t.Cleanup(func() { busyWaits = old })
	for name, c := range map[string]struct {
		set   func(*dock)
		swaps string
		says  string
		waits string
	}{
		"download refused":   {func(d *dock) { d.pullSays = `{"error":"no space left on device"}` }, "", "no space left on device). Nothing was changed.", ""},
		"nothing downloaded": {func(d *dock) { d.pullSays = "nothing" }, "", "still has the old one. Nothing was changed.", ""},
		"registry busy":      {func(d *dock) { d.pullSays = `{"error":"toomanyrequests: slow down"}` }, "", "", "too many requests"},
		"stop fails":         {func(d *dock) { d.stopFails = true }, "", "Portainer lost its connection to media halfway. app still runs the old version.", ""},
	} {
		t.Run(name, func(t *testing.T) {
			d, e := newDock(t, map[string]*box{"app": {image: "x/app", state: "running", old: true}})
			look(t, e)
			d.set(func() { c.set(d) })
			approve(e, "2/app")
			e.runAppUpdates(context.Background())
			u := named(t, e, "2/app")
			if d.swaps() != c.swaps || u.LastBad != (c.says != "") || !strings.Contains(u.LastText, c.says) || !strings.Contains(u.Waiting, c.waits) {
				t.Errorf("swapped %q, says %q, waits %q", d.swaps(), u.LastText, u.Waiting)
			}
			d.set(func() {
				if d.boxes["app"].state != "running" {
					t.Error("the app was left stopped")
				}
			})
		})
	}
}

func (d *dock) set(fn func()) { d.mu.Lock(); fn(); d.mu.Unlock() }

func (d *dock) swaps() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.recreated, " ")
}

func newDock(t *testing.T, boxes map[string]*box) (*dock, *Engine) {
	t.Helper()
	d := &dock{boxes: boxes, pulled: map[string]bool{}, env: map[string]string{}, dump: "-- PostgreSQL database cluster dump\nCREATE ROLE me;\n-- PostgreSQL database cluster dump complete\n", server: `{"ServerVersion":"2.33.1","UpdateAvailable":true,"LatestVersion":"2.33.5"}`}
	settings := func(version string) string {
		return `{"architecture":"amd64","os":"linux","created":"2026-01-02T03:04:05Z","config":{"Labels":{"org.opencontainers.image.version":"` + version + `"},"Env":[` + d.env[version] + `]}}`
	}
	port := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		p := r.URL.Path
		part := strings.Split(p, "/")
		if strings.HasSuffix(p, "/exec") || strings.Contains(p, "/docker/exec/") {
			d.ran(w, r, part)
			return
		}
		if len(part) > 6 && part[5] == "images" { // an image's id is its container's name, and which one it is
			part[6], _, _ = strings.Cut(part[6], "~")
		}
		if d.stack != nil && strings.HasPrefix(p, "/api/stacks") {
			d.stack.serve(t, d, w, r)
			return
		}
		switch {
		case p == "/api/endpoints":
			io.WriteString(w, `[{"Id":1,"Name":"main","Type":1,"URL":"unix:///x"},{"Id":2,"Name":"media","Type":2,"Agent":{"Version":"2.33.0"}},{"Id":3,"Name":"away","Type":2,"Status":2,"Agent":{"Version":"2.33.1"}}]`)
		case p == "/api/system/version":
			io.WriteString(w, d.server)
		case p == "/api/endpoints/2/docker/containers/json":
			if d.agent != "" {
				w.Header().Set("Portainer-Agent", d.agent)
			}
			var l []string
			for n, b := range d.boxes {
				l = append(l, fmt.Sprintf(`{"Id":%q,"Names":["/%s"],"Image":%q,"State":%q,"Status":%q%s}`, n, n, b.image, b.state, b.status, b.extra))
			}
			io.WriteString(w, "["+strings.Join(l, ",")+"]")
		case p == "/api/endpoints/1/docker/containers/json":
			io.WriteString(w, `[]`)
		case strings.HasSuffix(p, "/start") && r.Method == http.MethodPost:
			d.boxes[part[6]].state = "running"
			w.WriteHeader(204)
		case strings.HasPrefix(p, "/api/endpoints/2/docker/containers/"):
			b := d.boxes[part[6]]
			which := "~new"
			if b.old {
				which = "~old"
			}
			fmt.Fprintf(w, `{"Image":%q,"Config":{"Image":%q}%s}`, part[6]+which, b.image, d.inspect)
		case strings.HasSuffix(p, "/tag") && r.Method == http.MethodPost:
			if !strings.HasSuffix(p, "~old/tag") {
				t.Error("the name was given to the new image")
			}
			h, repo, tag := splitImage(r.URL.Query().Get("repo") + ":" + r.URL.Query().Get("tag"))
			delete(d.pulled, h+repo+tag)
			d.tags = append(d.tags, repo+":"+tag)
			w.WriteHeader(201)
		case p == "/api/endpoints/2/registries":
			io.WriteString(w, firstNonEmpty(d.private, "[]"))
		case p == "/api/endpoints/2/docker/images/create":
			b, _ := base64.StdEncoding.DecodeString(r.Header.Get("X-Registry-Auth"))
			d.auth = string(b) + " " + r.URL.Query().Get("fromImage") + " " + r.URL.Query().Get("tag")
			if !strings.Contains(d.pullSays, "error") && d.pullSays != "nothing" {
				h, repo, tag := splitImage(r.URL.Query().Get("fromImage") + ":" + r.URL.Query().Get("tag"))
				d.pulled[h+repo+tag] = true
			}
			if d.pullSays == "nothing" {
				return
			}
			io.WriteString(w, `{"status":"Pulling"}`+"\n"+firstNonEmpty(d.pullSays, `{"status":"Done"}`)+"\n")
		case strings.HasPrefix(p, "/api/endpoints/2/docker/images/") && d.boxes[part[6]] == nil: // by name: what was pulled last
			h, repo, tag := splitImage(strings.TrimSuffix(strings.TrimPrefix(p, "/api/endpoints/2/docker/images/"), "/json"))
			switch {
			case !d.pulled[h+repo+tag]:
				io.WriteString(w, `{"RepoDigests":["x@sha256:old"],`+settings("1.0")[1:])
			case d.private != "":
				io.WriteString(w, `{"RepoDigests":["x@sha256:secret"],`+settings("3.0")[1:])
			default:
				io.WriteString(w, `{"RepoDigests":["x@sha256:new"],`+settings("2.0")[1:])
			}
		case d.private != "" && strings.Contains(p, "/docker/distribution/"):
			w.WriteHeader(401)
			io.WriteString(w, `{"message":"errors: denied: denied"}`)
		case strings.HasPrefix(p, "/api/endpoints/2/docker/images/"):
			b := d.boxes[part[6]]
			digest, version := "sha256:new", "2.0"
			if b.old {
				digest, version = "sha256:old", "1.0"
			}
			io.WriteString(w, `{"RepoDigests":["x@`+digest+`"],`+settings(version)[1:])
		case d.busy > 0 && strings.Contains(p, "/docker/distribution/"):
			d.busy--
			w.WriteHeader(500)
			io.WriteString(w, `{"message":"`+firstNonEmpty(d.why, "toomanyrequests: retry-after: 471.055µs, allowed: 44000/minute")+`"}`)
		case strings.Contains(p, "/docker/distribution/"):
			io.WriteString(w, `{"Descriptor":{"digest":"sha256:new"}}`)
		case strings.HasSuffix(p, "/recreate"):
			n := part[5]
			var in struct{ PullImage bool }
			_ = json.NewDecoder(r.Body).Decode(&in)
			h, repo, tag := splitImage(d.boxes[n].image)
			if in.PullImage || !d.pulled[h+repo+tag] && len(d.tags) == 0 {
				t.Errorf("%s was swapped without its new image", n)
			}
			if d.stopFails {
				d.boxes[n].state = "exited"
				w.WriteHeader(500)
				io.WriteString(w, `{"message":"Error recreating container","details":"stop container error: error during connect: Post \"https://x/stop\": EOF"}`)
				return
			}
			d.recreated = append(d.recreated, n)
			if !d.noSwap {
				d.boxes[n].old = !d.pulled[h+repo+tag]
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
			d.mu.Lock()
			io.WriteString(w, settings("2.0"))
			d.mu.Unlock()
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
	st, err := store.Open(storeDir(t))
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
		"agent":    {image: "portainer/agent:latest", state: "running", old: true}, // listed with Portainer itself
		"own":      {image: "portainer/portainer-ce:lts", state: "running", old: true},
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
		"2/db":       {"1.0", "2.0", "", true},
		"2/own":      {"1.0", "2.0", "Portainer's own", false},
		"2/swarmed":  {"1.0", "2.0", "Swarm", false},
	} {
		u := named(t, e, slot)
		if u.Version != want.version || u.Latest != want.latest || u.CanUpdate() != want.can || !strings.Contains(u.Problem+u.ByHand, want.says) || u.Server != "media" {
			t.Errorf("%s: %+v", slot, u)
		}
	}
	for slot, want := range map[string]string{"2/db": UpdateAuto, "2/tautulli": UpdateAuto, "2/own": UpdateAsk, "2/swarmed": UpdateAsk} {
		if u := named(t, e, slot); u.Mode != want {
			t.Errorf("%s: %s", slot, u.Mode)
		}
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
	e.SetAppUpdate(ctx, "2/ask", AppUpdateChoice{Mode: UpdateAsk}) // "auto" is left as it comes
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
	if u := named(t, e, "2/backtrackarr"); u.care() != careSelf || !u.CanUpdate() {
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
	// An agent that was just upgraded says so before Portainer knows.
	d.set(func() { d.agent = "2.33.5" })
	look(t, e)
	if l = e.PortainerParts(context.Background()); l[2].Ready || l[2].Version != "2.33.5" {
		t.Fatalf("%+v", l[2])
	}
	d.set(func() { d.agent = "" })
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
