package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

const (
	testStackFile = "services:\n  app:\n    image: x/app\n    environment:\n      KEY: ${KEY}\n  db:\n    image: x/helper\n  tool:\n    image: x/tool\n    profiles: [debug]\n"
	testStackEnv  = `[{"name":"KEY","value":"s3cret"}]`
	inTestStack   = `,"Labels":{"com.docker.compose.project":"notes","com.docker.compose.service":"%s"}`
)

// dockStack is the stack "notes" in the pretend Portainer.
type dockStack struct {
	later   bool   // answers first and deploys afterwards, as newer ones do
	fails   string // stops the app, then fails with this
	stops   string // the new database stops, and the redeploy fails with this
	git     bool
	status  int
	looks   int // while deploying
	deploys []string
}

func service(name string) string { return strings.Replace(inTestStack, "%s", name, 1) }

func (s *dockStack) one() string {
	git := "null"
	if s.git {
		git = `{"ReferenceName":"refs/heads/main","Authentication":{"Username":"me","Password":""}}`
	}
	why := ""
	if s.status == 4 {
		why = `,"DeploymentStatus":[{"Status":3},{"Status":4,"Message":"` + s.fails + `"}]`
	}
	b, _ := json.Marshal(max(s.status, 1))
	return `{"Id":7,"Name":"notes","Type":2,"EndpointId":2,"Status":` + string(b) + `,"Env":` + testStackEnv + `,"GitConfig":` + git + why + `}`
}

func (s *dockStack) serve(t *testing.T, d *dock, w http.ResponseWriter, r *http.Request) {
	deploy := func(pull bool) bool {
		if s.fails != "" {
			d.boxes["app"].state = "exited"
			return false
		}
		for _, n := range []string{"app", "db"} {
			b := d.boxes[n]
			if b == nil {
				b = &box{image: "x/app", extra: service(n)}
				d.boxes[n] = b
			}
			h, repo, tag := splitImage(b.image)
			if pull {
				d.pulled[h+repo+tag] = true
			}
			b.old, b.state = !d.pulled[h+repo+tag], "running"
			if s.stops != "" && !b.old && n == "db" { // the new database falls over, and the redeploy with it
				b.state = "exited"
				return false
			}
		}
		return true
	}
	switch p := r.Method + " " + r.URL.Path; p {
	case "GET /api/stacks":
		io.WriteString(w, `[`+s.one()+`,{"Id":8,"Name":"off","Type":2,"EndpointId":2,"Status":2,"Env":null}]`)
	case "GET /api/stacks/7":
		if s.status == 3 {
			if s.looks++; s.looks > 2 {
				s.status = 1
				if !deploy(true) {
					s.status = 4
				}
			}
		}
		io.WriteString(w, s.one())
	case "GET /api/stacks/7/file":
		b, _ := json.Marshal(map[string]string{"StackFileContent": testStackFile})
		w.Write(b)
	case "PUT /api/stacks/7", "PUT /api/stacks/7/git/redeploy":
		b, _ := io.ReadAll(r.Body)
		s.deploys = append(s.deploys, p+" "+string(b))
		if r.URL.Query().Get("endpointId") != "2" {
			t.Error("the wrong server")
		}
		if b := d.boxes["app"]; b != nil && b.old && !d.pulled["registry-1.docker.iox/applatest"] {
			t.Error("redeployed before the new image was there")
		}
		if s.later {
			s.status, s.looks = 3, 0
		} else if !deploy(strings.Contains(string(b), `"PullImage":true`)) {
			w.WriteHeader(500)
			io.WriteString(w, `{"message":"failed","details":"`+s.fails+s.stops+`"}`)
			return
		}
		io.WriteString(w, s.one())
	default:
		http.NotFound(w, r)
	}
}

func notes(t *testing.T, e *Engine) UpdateUnit {
	t.Helper()
	l := e.UpdateUnits(context.Background())
	for _, u := range l {
		if u.Slot == "2/stack:7" {
			return u
		}
	}
	t.Fatalf("no stack in %+v", l)
	return UpdateUnit{}
}

func newNotes(t *testing.T, s *dockStack) (*dock, *Engine) {
	d, e := newDock(t, map[string]*box{
		"app":  {image: "x/app", state: "running", old: true, extra: service("app")},
		"db":   {image: "x/helper", state: "running", old: true, extra: service("db")},
		"solo": {image: "x/solo", state: "running", old: true},
	})
	d.set(func() { d.stack = s })
	return d, e
}

// A stack is one update: every image first, then one redeploy with its own
// file and variables. Its containers are never swapped one by one.
func TestStackIsUpdatedAsOne(t *testing.T) {
	ctx := context.Background()
	for name, s := range map[string]*dockStack{"at once": {}, "later": {later: true}, "git": {git: true}} {
		t.Run(name, func(t *testing.T) {
			d, e := newNotes(t, s)
			look(t, e)
			if n := len(e.UpdateUnits(ctx)); n != 2 {
				t.Fatalf("%d on the page", n)
			}
			u := notes(t, e)
			if !u.Many() || !u.CanUpdate() || len(u.ReadyApps()) != 2 || len(u.Missing) != 0 || u.Mode != UpdateAuto {
				t.Fatalf("%+v", u)
			}
			e.SetAppUpdate(ctx, "2/solo", AppUpdateChoice{Mode: UpdateAsk})
			if err := e.SetAppUpdate(ctx, "2/stack:7", AppUpdateChoice{Mode: UpdateAsk}); err != nil {
				t.Fatal(err)
			}
			e.runAppUpdates(ctx)
			if len(s.deploys) != 0 {
				t.Fatal("updated without a yes")
			}
			if err := e.SetAppUpdate(ctx, "2/stack:7", AppUpdateChoice{Mode: UpdateAuto}); err != nil {
				t.Fatal(err)
			}
			e.runAppUpdates(ctx)
			if len(s.deploys) != 1 || d.swaps() != "" {
				t.Fatalf("redeployed %q, swapped %q", s.deploys, d.swaps())
			}
			var in struct {
				StackFileContent, RepositoryReferenceName, RepositoryUsername string
				Env                                                           json.RawMessage
				RepullImageAndRedeploy, RepositoryAuthentication              bool
			}
			at, body, _ := strings.Cut(s.deploys[0], "{")
			json.Unmarshal([]byte("{"+body), &in)
			if string(in.Env) != testStackEnv || !in.RepullImageAndRedeploy {
				t.Errorf("sent %s", s.deploys[0])
			}
			if s.git && (!strings.Contains(at, "/git/redeploy") || in.RepositoryReferenceName != "refs/heads/main" || !in.RepositoryAuthentication || in.RepositoryUsername != "me") ||
				!s.git && in.StackFileContent != testStackFile {
				t.Errorf("sent %s", s.deploys[0])
			}
			if u = notes(t, e); u.LastBad || u.LastText != "Updated app from 1.0 to 2.0 and db from 1.0 to 2.0." || u.Ready() || u.Swap != "" {
				t.Errorf("%+v", u)
			}
			look(t, e)
			e.runAppUpdates(ctx)
			if len(s.deploys) != 1 || notes(t, e).Ready() {
				t.Error("updated twice")
			}
			if v, _ := e.st.GetKV(ctx, appUpdateStateKV); strings.Contains(v, "s3cret") {
				t.Error("a stack's variables were kept")
			}
		})
	}
}

func TestStackRedeployFails(t *testing.T) {
	for _, later := range []bool{false, true} {
		s := &dockStack{later: later, fails: "port is already allocated"}
		d, e := newNotes(t, s)
		look(t, e)
		if err := e.SetAppUpdate(context.Background(), "2/stack:7", AppUpdateChoice{Mode: UpdateAuto}); err != nil {
			t.Fatal(err)
		}
		e.runAppUpdates(context.Background())
		e.runAppUpdates(context.Background())
		u := notes(t, e)
		if len(s.deploys) != 1 || !u.LastBad || !strings.Contains(u.LastText, "port is already allocated. Everything in it still runs.") {
			t.Errorf("%d redeploys: %s", len(s.deploys), u.LastText)
		}
		d.set(func() {
			if d.boxes["app"].state != "running" {
				t.Error("the app was left stopped")
			}
		})
	}
}

// A download that fails leaves the whole stack alone.
func TestStackDownloadFails(t *testing.T) {
	s := &dockStack{}
	d, e := newNotes(t, s)
	look(t, e)
	d.set(func() { d.pullSays = `{"error":"no space left on device"}` })
	if err := e.SetAppUpdate(context.Background(), "2/stack:7", AppUpdateChoice{Mode: UpdateAuto}); err != nil {
		t.Fatal(err)
	}
	e.runAppUpdates(context.Background())
	if u := notes(t, e); len(s.deploys) != 0 || !strings.Contains(u.LastText, "no space left on device). Nothing was changed.") {
		t.Errorf("%d redeploys: %s", len(s.deploys), u.LastText)
	}
}

// An app that is in the stack's file but not on the server is told, and comes back with a yes.
func TestStackWithAMissingApp(t *testing.T) {
	ctx := context.Background()
	s := &dockStack{}
	d, e := newNotes(t, s)
	d.set(func() { delete(d.boxes, "app"); d.boxes["db"].old = false })
	look(t, e)
	e.SetAppUpdate(ctx, "2/stack:7", AppUpdateChoice{Mode: UpdateAuto})
	e.runAppUpdates(ctx)
	u := notes(t, e)
	if !slices.Equal(u.Missing, []string{"app"}) || !u.CanRedeploy() || u.CanUpdate() || len(s.deploys) != 0 {
		t.Fatalf("%+v", u)
	}
	e.editUpdate(ctx, u.Slot, func(a *AppUpdate) { a.Approved = redeployOnly })
	e.runAppUpdates(ctx)
	if u = notes(t, e); len(s.deploys) != 1 || len(u.Missing) != 0 || len(u.Apps) != 2 || u.LastBad || u.CanRedeploy() {
		t.Fatalf("%d redeploys, %+v", len(s.deploys), u)
	}
}

func TestStackChoice(t *testing.T) {
	app := func(name, mode, image string) AppUpdate {
		u := AppUpdate{Name: name, Image: image, DB: dbKind(image, imageConfig{}), State: "running", Digest: "sha256:x"}
		u.choose(AppUpdateChoice{Mode: mode})
		return u
	}
	s := AppUpdate{Kind: stackKind, Name: "notes"}
	for _, c := range []struct {
		apps   []AppUpdate
		choice string
		want   string
		says   string
	}{
		{apps: []AppUpdate{app("a", UpdateAuto, "x/a"), app("b", UpdateAuto, "x/b")}, want: UpdateAuto},
		{apps: []AppUpdate{app("a", UpdateAuto, "x/a"), app("b", UpdateAsk, "x/b")}, want: UpdateAsk},
		{apps: []AppUpdate{app("a", UpdateOff, "x/a")}, want: UpdateOff},
		{apps: []AppUpdate{app("a", "", "x/a"), app("b_db", "", "postgres:17")}, want: UpdateAuto, says: "It has a database in it (b_db), which is backed up first."},
		{apps: []AppUpdate{app("a", UpdateOff, "x/a"), app("b_db", "", "postgres:17")}, want: UpdateOff},
		{apps: []AppUpdate{app("a", "", "x/a"), app("b_db", UpdateAsk, "postgres:17")}, want: UpdateAsk},
		{apps: []AppUpdate{app("proxy", "", "x/swag")}, want: UpdateAuto, says: "between 3 and 5 at night"},
		{apps: []AppUpdate{app("a", UpdateOff, "x/a")}, choice: UpdateAuto, want: UpdateAuto},
	} {
		u := stackUnit(s, c.apps, AppUpdateChoice{Mode: c.choice}, c.choice != "")
		if u.Mode != c.want || !strings.Contains(u.Care(), c.says) {
			t.Errorf("%s, %q: %+v", u.Mode, u.Care(), c)
		}
	}
	// Apps that share a network are fine together, and not across stacks.
	vpn := runningContainer{ID: "1", Name: "vpn", Env: 2, StackSlot: "2/stack:7"}
	loader := runningContainer{ID: "2", Name: "loader", Env: 2, StackSlot: "2/stack:7", Network: "container:1"}
	all := []runningContainer{vpn, loader}
	if sharesNetwork(vpn, all)+sharesNetwork(loader, all) != "" {
		t.Error("one stack")
	}
	loader.StackSlot = "2/stack:8"
	if all[1] = loader; sharesNetwork(vpn, all) == "" || sharesNetwork(loader, all) == "" {
		t.Error("two stacks")
	}
	if l, err := stackServices("x-a: &a {restart: always}\nservices:\n  one: {<<: *a, image: a}\n  two: {deploy: {replicas: 0}}\n  three:\n"); err != nil || !slices.Equal(l, []string{"one", "three"}) {
		t.Errorf("%v %v", l, err)
	}
}

// A yes counts only for the build it was given for. When a newer one came out
// since the last check, the page says so, and the next yes gets that one.
func TestNewerBuildAsksAgain(t *testing.T) {
	ctx := context.Background()
	stale := func(u *AppUpdate) { u.Digest = "sha256:older" }
	s := &dockStack{}
	d, e := newNotes(t, s)
	look(t, e)
	e.SetAppUpdate(ctx, "2/stack:7", AppUpdateChoice{Mode: UpdateAsk})
	e.SetAppUpdate(ctx, "2/solo", AppUpdateChoice{Mode: UpdateAsk})
	e.editUpdate(ctx, "2/app", stale)
	e.editUpdate(ctx, "2/solo", stale)
	yes := func() {
		digest := notes(t, e).Digest
		e.editUpdate(ctx, "2/stack:7", func(u *AppUpdate) { u.Approved = digest })
		approve(e, "2/solo")
		e.runAppUpdates(ctx)
	}
	yes()
	if len(s.deploys) != 0 || d.swaps() != "" {
		t.Fatalf("updated to a build nobody agreed to: %q %q", s.deploys, d.swaps())
	}
	for _, u := range []AppUpdate{notes(t, e).AppUpdate, named(t, e, "2/solo")} {
		if u.Approved != "" || !u.CanUpdate() || !u.LastBad || !strings.Contains(u.LastText, "Press Update again") {
			t.Errorf("%s: %+v", u.Slot, u)
		}
	}
	yes()
	if len(s.deploys) != 1 || d.swaps() != "solo" {
		t.Fatalf("second yes: %q %q", s.deploys, d.swaps())
	}
	for _, u := range []AppUpdate{notes(t, e).AppUpdate, named(t, e, "2/solo")} {
		if u.LastBad || !strings.HasPrefix(u.LastText, "Updated") {
			t.Errorf("%s: %+v", u.Slot, u)
		}
	}
}

// A check that finds an even newer build than the one someone said yes to
// drops that yes, and says so on the page. It says nothing when the update
// goes ahead by itself, or is under way already.
func TestCheckSaysWhenItDropsAYes(t *testing.T) {
	ctx := context.Background()
	slots := []string{"2/stack:7", "2/solo"}
	for _, c := range []struct {
		name, mode, doing string
		says              bool
	}{
		{"asks first", UpdateAsk, "", true},
		{"by itself", UpdateAuto, "", false},
		{"under way", UpdateAsk, "2/solo", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, e := newNotes(t, &dockStack{})
			look(t, e)
			for _, slot := range slots {
				e.SetAppUpdate(ctx, slot, AppUpdateChoice{Mode: c.mode})
				e.editUpdate(ctx, slot, func(u *AppUpdate) { u.Digest, u.Approved = "sha256:older", "sha256:older" })
			}
			if c.doing != "" {
				e.updating(c.doing, "Downloading the new image")
			}
			look(t, e)
			solo := named(t, e, "2/solo")
			if solo.Digest == "" || solo.Digest == "sha256:older" || solo.Approved != "" {
				t.Fatalf("the yes was for another build: %+v", solo)
			}
			if got := solo.LastBad && strings.Contains(solo.LastText, "Press Update again"); got != c.says {
				t.Errorf("solo says so: %v, want %v (%q)", got, c.says, solo.LastText)
			}
			if st := notes(t, e); c.doing == "" && (st.LastBad && strings.Contains(st.LastText, "Press Update again")) != c.says {
				t.Errorf("stack: %q", st.LastText)
			}
			look(t, e) // looking again changes nothing
			if u := named(t, e, "2/solo"); u.LastText != solo.LastText || u.LastAt != solo.LastAt {
				t.Errorf("after another look: %q %d", u.LastText, u.LastAt)
			}
		})
	}
}
