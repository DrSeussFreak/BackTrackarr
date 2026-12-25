package core

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// newJoplin is the stack "notes" with a Postgres as its db.
func newJoplin(t *testing.T, s *dockStack) (*dock, *Engine) {
	d, e := newNotes(t, s)
	d.set(func() {
		delete(d.boxes, "solo")
		d.boxes["db"].image = "postgres:17"
		d.env["1.0"], d.env["2.0"] = `"PG_MAJOR=17","POSTGRES_PASSWORD=s3cret"`, `"PG_MAJOR=17"`
	})
	return d, e
}

func backupText(t *testing.T, e *Engine, name string) string {
	t.Helper()
	var b strings.Builder
	if err := e.ReadDatabaseBackup(name, func(r io.Reader) error {
		z, err := gzip.NewReader(r)
		if err == nil {
			_, err = io.Copy(&b, z)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// A stack with a database updates by itself: the database is backed up, then
// everything is redeployed.
func TestDatabaseIsBackedUpFirst(t *testing.T) {
	ctx := context.Background()
	s := &dockStack{}
	d, e := newJoplin(t, s)
	look(t, e)
	if u := notes(t, e); u.Mode != UpdateAuto || !strings.Contains(u.Care(), "(db), which is backed up first") {
		t.Fatalf("%s %q", u.Mode, u.Care())
	}
	e.runAppUpdates(ctx)
	u := notes(t, e)
	if len(s.deploys) != 1 || u.LastBad || !strings.HasSuffix(u.LastText, "Its database was backed up first.") {
		t.Fatalf("%d redeploys: %s", len(s.deploys), u.LastText)
	}
	l := e.DatabaseBackups()
	if len(l) != 1 || l[0].Of != "media.db" || backupText(t, e, l[0].Name) != d.dump {
		t.Fatalf("%+v", l)
	}
	if e.ReadDatabaseBackup("../"+l[0].Name, nil) == nil {
		t.Error("read a file outside the folder")
	}
	if d.execs[0] != "dump db" || len(d.tags) != 0 {
		t.Errorf("%v %v", d.execs, d.tags)
	}
	if v, _ := e.st.GetKV(ctx, appUpdateStateKV); strings.Contains(v, "s3cret") {
		t.Error("a password was kept")
	}
}

// Without a whole backup nothing is changed, and it asks. A yes after that goes ahead.
func TestDatabaseBackupFails(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*dock)
		says string
	}{
		"refused":    {func(d *dock) { d.dumpCode = 1 }, "pg_dumpall: error: no such role"},
		"cut short":  {func(d *dock) { d.cut = true }, "the connection was lost halfway"},
		"unfinished": {func(d *dock) { d.dump = "-- PostgreSQL database cluster dump\n" }, "the backup wasn't complete"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := &dockStack{}
			d, e := newJoplin(t, s)
			d.set(func() { c.set(d) })
			look(t, e)
			e.runAppUpdates(ctx)
			look(t, e)
			e.runAppUpdates(ctx) // not again by itself
			u := notes(t, e)
			if len(s.deploys) != 0 || !u.LastBad || !strings.Contains(u.LastText, "db couldn't be backed up first: "+c.says) || !strings.Contains(u.LastText, "Nothing was changed.") || u.Hold == "" {
				t.Fatalf("%d redeploys, %q, hold %q", len(s.deploys), u.LastText, u.Hold)
			}
			if n := len(slices.DeleteFunc(slices.Clone(d.execs), func(x string) bool { return x != "dump db" })); n != 1 {
				t.Errorf("tried %d times", n)
			}
			if len(e.DatabaseBackups()) != 0 || !slices.Contains(d.tags, "library/postgres:17") {
				t.Errorf("left behind: %v, tags %v", e.DatabaseBackups(), d.tags)
			}
			if err := e.ApproveUpdate(ctx, u.Slot, true); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 500 && notes(t, e).Ready(); i++ {
				time.Sleep(5 * time.Millisecond)
			}
			if u = notes(t, e); len(s.deploys) != 1 || u.LastBad || strings.Contains(u.LastText, "backed up") || u.Hold != "" {
				t.Errorf("%d redeploys: %+v", len(s.deploys), u.AppUpdate)
			}
		})
	}
}

// A new database that doesn't start is replaced by the old one, whether the
// redeploy itself says so or not, and that version isn't tried again.
func TestDatabaseIsPutBack(t *testing.T) {
	for name, set := range map[string]func(*dock, *dockStack){
		"never answers":  func(d *dock, _ *dockStack) { d.sickNew = true },
		"redeploy fails": func(d *dock, s *dockStack) { d.sickNew, s.stops = true, "container db is unhealthy" },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := &dockStack{}
			d, e := newJoplin(t, s)
			d.set(func() { set(d, s) })
			look(t, e)
			e.runAppUpdates(ctx)
			look(t, e)
			e.runAppUpdates(ctx)
			u := notes(t, e)
			if len(s.deploys) != 2 || !strings.Contains(s.deploys[1], `"PullImage":false`) || !strings.Contains(s.deploys[1], "s3cret") {
				t.Fatalf("redeployed %d times: %v", len(s.deploys), s.deploys)
			}
			d.set(func() {
				if b := d.boxes["db"]; !b.old || b.state != "running" || d.boxes["app"].state != "running" || d.boxes["app"].old {
					t.Errorf("db old %v %s, app old %v %s", b.old, b.state, d.boxes["app"].old, d.boxes["app"].state)
				}
			})
			if l := e.DatabaseBackups(); !u.LastBad || !strings.Contains(u.LastText, "the old one was put back, and it runs") || len(l) != 1 || !strings.Contains(u.LastText, l[0].Name) {
				t.Errorf("%s", u.LastText)
			}
			if !u.DidFail() || !u.CanUpdate() {
				t.Errorf("%+v", u.AppUpdate)
			}
		})
	}
}

// The same for a database outside a stack; and when even the old one won't
// come back, that is said.
func TestDatabaseAlone(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, inspect, says string
		sick, noSwap        bool
		swaps               string
	}{
		{name: "fine", says: "Updated from 1.0 to 2.0. It was backed up first.", swaps: "db"},
		{name: "sick", sick: true, says: "the old one was put back, and it runs. Its data was backed up just before, in media.db-", swaps: "db db"},
		{name: "loose", inspect: `,"Mounts":[{"Type":"volume","Name":"` + strings.Repeat("a1", 32) + `"}]`, says: "the new container could start empty"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, e := newDock(t, map[string]*box{"db": {image: "postgres:17", state: "running", old: true}})
			d.set(func() { d.sickNew, d.inspect = c.sick, c.inspect })
			look(t, e)
			e.runAppUpdates(ctx)
			e.runAppUpdates(ctx)
			if u := named(t, e, "2/db"); d.swaps() != c.swaps || !strings.Contains(u.LastText, c.says) {
				t.Errorf("swapped %q: %s", d.swaps(), u.LastText)
			}
		})
	}
	// Accepting one risk isn't accepting the next.
	d, e := newDock(t, map[string]*box{"db": {image: "postgres:17", state: "running", old: true}})
	d.set(func() {
		d.dumpCode, d.inspect = 1, `,"Mounts":[{"Type":"volume","Name":"`+strings.Repeat("a1", 32)+`"}]`
	})
	look(t, e)
	yes := func() { // what ApproveUpdate keeps
		e.editUpdate(ctx, "2/db", func(u *AppUpdate) { u.Approved, u.Anyway = u.Digest, u.Hold })
		e.runAppUpdates(ctx)
	}
	e.runAppUpdates(ctx)
	yes()
	if u := named(t, e, "2/db"); d.swaps() != "" || !strings.Contains(u.LastText, "couldn't be backed up") {
		t.Fatalf("swapped %q: %s", d.swaps(), u.LastText)
	}
	yes()
	if u := named(t, e, "2/db"); d.swaps() != "db" || u.LastBad {
		t.Fatalf("swapped %q: %s", d.swaps(), u.LastText)
	}
}

func TestDatabaseMajorVersion(t *testing.T) {
	ctx := context.Background()
	major := func(d *dock, image, was, now string) {
		d.set(func() { d.boxes["db"].image, d.env["1.0"], d.env["2.0"] = image, was, now })
	}
	// Postgres never crosses one, not even with a yes.
	s := &dockStack{}
	d, e := newJoplin(t, s)
	major(d, "postgres:latest", `"PG_MAJOR=17"`, `"PG_MAJOR=18"`)
	look(t, e)
	u := notes(t, e)
	if u.CanUpdate() || u.CanRedeploy() || !strings.Contains(u.Blocked, "gives PostgreSQL 18, and this database is 17") || e.ApproveUpdate(ctx, u.Slot, true) == nil {
		t.Fatalf("%+v", u.AppUpdate)
	}
	e.runAppUpdates(ctx)
	// Nor when that only shows once the image is there.
	e.editUpdate(ctx, "2/db", func(a *AppUpdate) { a.Blocked, a.LMajor = "", "" })
	e.runAppUpdates(ctx)
	if u = notes(t, e); len(s.deploys) != 0 || !strings.Contains(u.LastText, "It would not start") || !slices.Contains(d.tags, "library/postgres:latest") {
		t.Fatalf("%d redeploys, tags %v: %s", len(s.deploys), d.tags, u.LastText)
	}
	// Others ask first, because they can't go back.
	s = &dockStack{}
	d, e = newJoplin(t, s)
	major(d, "mariadb:latest", `"MARIADB_VERSION=1:11.4.2+maria~ubu2404"`, `"MARIADB_VERSION=1:11.8.1+maria~ubu2404"`)
	look(t, e)
	e.runAppUpdates(ctx)
	if u = notes(t, e); len(s.deploys) != 0 || !strings.Contains(u.LastText, "from version 11.4 to 11.8") || u.Hold == "" {
		t.Fatalf("%d redeploys: %s", len(s.deploys), u.LastText)
	}

	for _, x := range []struct{ kind, ref, env, want string }{
		{dbPostgres, "postgres:latest", "PG_MAJOR=16", "16"}, {dbPostgres, "x/pgvecto-rs:pg14-v0.2", "PG_MAJOR=14", "14"},
		{dbPostgres, "postgres:15-alpine", "", "15"}, {dbPostgres, "postgres", "", ""}, {dbRedis, "redis:7.2-alpine", "", "7"},
		{dbMySQL, "mysql:8", "MYSQL_VERSION=8.4.3-1.el9", "8.4"}, {dbMySQL, "mysql:8", "", ""}, {dbMongo, "mongo:7", "MONGO_VERSION=7.0.14", "7.0"},
	} {
		var c imageConfig
		c.Config.Env = []string{x.env}
		if got := dbMajor(x.kind, x.ref, c); got != x.want {
			t.Errorf("%+v: %q", x, got)
		}
	}
	for ref, want := range map[string]string{"postgres:17": careDB, "x/immich-postgres": careDB, "prodrigestivill/postgres-backup-local": "", "mongo-express": "",
		"redis": careDB, "lscr.io/linuxserver/swag": careNet, "cloudflare/cloudflared": careNet, "plexinc/pms-docker": carePlex, "linuxserver/plex": carePlex, "x/backtrackarr": careSelf, "x/app": "", "": ""} {
		if got := careOf(ref); got != want {
			t.Errorf("%s: %q", ref, got)
		}
	}
}

// A Redis password on its command line is used, and isn't kept.
func TestRedisPassword(t *testing.T) {
	d, e := newDock(t, map[string]*box{"cache": {image: "redis:8", state: "running", old: true}})
	d.set(func() {
		d.dump = "REDIS0012 and more"
		d.inspect = `,"Config":{"Image":"redis:8","Cmd":["redis-server","--requirepass","hush"]}`
	})
	look(t, e)
	e.runAppUpdates(context.Background())
	if u := named(t, e, "2/cache"); d.swaps() != "cache" || !slices.Contains(d.execs, "dump cache REDISCLI_AUTH=hush") {
		t.Errorf("%q %v: %s", d.swaps(), d.execs, u.LastText)
	}
	if v, _ := e.st.GetKV(context.Background(), appUpdateStateKV); strings.Contains(v, "hush") {
		t.Error("the password was kept")
	}
}

// Only so many backups are kept, and only for the same database.
func TestDatabaseBackupsKept(t *testing.T) {
	_, e := newDock(t, map[string]*box{})
	for _, n := range []string{"media.db-20260101-000000.sql.gz", "media.db-20260102-000000.sql.gz", "media.db-20260103-000000.sql.gz", "media.db2-20260101-000000.sql.gz"} {
		if err := e.st.WritePrivateFile(e.databaseDir()+"/"+n, func(w io.Writer) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	d, e2 := newDock(t, map[string]*box{"db": {image: "postgres:17", state: "running", old: true}})
	e2.st = e.st
	_ = d
	look(t, e2)
	e2.runAppUpdates(context.Background())
	var got []string
	for _, b := range e2.DatabaseBackups()[1:] {
		got = append(got, b.Name)
	}
	if want := []string{"media.db-20260103-000000.sql.gz", "media.db-20260102-000000.sql.gz", "media.db2-20260101-000000.sql.gz"}; !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
	full := &dumpCheck{to: io.Discard, free: func() int64 { return 5 }}
	if _, err := full.Write([]byte("x")); err == nil {
		t.Error("filled the disk")
	}
}

// What other apps are reached through waits for the night, unless someone says yes.
func TestQuietHour(t *testing.T) {
	was := updClock
	t.Cleanup(func() { updClock = was })
	at := func(h int) { updClock = func() time.Time { return time.Date(2026, 1, 2, h, 30, 0, 0, time.Local) } }
	ctx := context.Background()
	d, e := newDock(t, map[string]*box{"swag": {image: "linuxserver/swag", state: "running", old: true}, "app": {image: "x/app", state: "running", old: true}})
	look(t, e)
	at(20)
	e.runAppUpdates(ctx)
	if u := named(t, e, "2/swag"); d.swaps() != "app" || u.Waiting != "for the night, between 3 and 5" {
		t.Fatalf("%q %q", d.swaps(), u.Waiting)
	}
	at(3)
	e.runAppUpdates(ctx)
	if u := named(t, e, "2/swag"); d.swaps() != "app swag" || u.LastBad || u.Waiting != "" {
		t.Fatalf("%q %+v", d.swaps(), u)
	}
	at(20)
	d, e = newDock(t, map[string]*box{"swag": {image: "linuxserver/swag", state: "running", old: true}})
	look(t, e)
	approve(e, "2/swag")
	if e.runAppUpdates(ctx); d.swaps() != "swag" {
		t.Error("a yes had to wait")
	}
}

func TestBackTrackarrGoesLast(t *testing.T) {
	d, e := newDock(t, map[string]*box{"a-backtrackarr": {image: "x/backtrackarr", state: "running", old: true}, "b": {image: "x/b", state: "running", old: true}, "c": {image: "x/c", state: "running", old: true}})
	look(t, e)
	if e.runAppUpdates(context.Background()); d.swaps() != "b c a-backtrackarr" {
		t.Error(d.swaps())
	}
}

// Plex waits for viewers and for recordings; a server without a tuner is fine.
func TestPlexWaitsForRecordings(t *testing.T) {
	sessions, grabs := `{"MediaContainer":{"size":1,"Metadata":[{"title":"x"}]}}`, ""
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/status/sessions":
			io.WriteString(w, sessions)
		case r.URL.Path == "/media/subscriptions/scheduled" && grabs != "":
			io.WriteString(w, grabs)
		default:
			http.NotFound(w, r)
		}
	}))
	defer px.Close()
	d, e := newDock(t, map[string]*box{"plex": {image: "plexinc/pms-docker", state: "running", old: true}})
	e.plex = &plex.Client{BaseURL: px.URL, HTTP: px.Client()}
	look(t, e)
	for _, c := range []struct{ sessions, grabs, waits, swaps string }{
		{sessions, "", "for 1 stream to end", ""},
		{`{"MediaContainer":{}}`, `{"MediaContainer":{"MediaGrabOperation":[{"status":"inprogress"},{"status":"scheduled"}]}}`, "for 1 recording to end", ""},
		{`{"MediaContainer":{}}`, "", "", "plex"},
	} {
		sessions, grabs = c.sessions, c.grabs
		e.runAppUpdates(context.Background())
		if u := named(t, e, "2/plex"); u.Waiting != c.waits || d.swaps() != c.swaps {
			t.Errorf("waits %q, swapped %q; want %+v", u.Waiting, d.swaps(), c)
		}
	}
}

// What was set to ask or off before stays that way until the one question is
// answered, and is never asked about again. New choices aren't in it.
func TestOldChoices(t *testing.T) {
	ctx := context.Background()
	const before = `{"2/ask":{"mode":"ask"},"2/off":{"mode":"off"},"2/auto":{"mode":"auto"},"2/gone":{"mode":"off"}}`
	names := func(e *Engine) (l []string) {
		for _, u := range e.OldChoices(ctx) {
			l = append(l, u.Name)
		}
		return l
	}
	for _, yes := range []bool{true, false} {
		d, e := newDock(t, map[string]*box{"ask": {image: "x/ask", state: "running", old: true}, "off": {image: "x/off", state: "running", old: true}, "auto": {image: "x/auto", state: "running", old: true},
			"new": {image: "x/new", state: "running", old: true}, "later": {image: "x/later", state: "running", old: true}})
		e.st.SetKV(ctx, appUpdateSettingsKV, before)
		look(t, e)
		e.SetAppUpdate(ctx, "2/later", AppUpdateChoice{Mode: UpdateAsk})
		e.runAppUpdates(ctx)
		if l := names(e); !slices.Equal(l, []string{"ask", "off"}) || d.swaps() != "auto new" {
			t.Fatalf("listed %v, updated %q", l, d.swaps())
		}
		var slots []string
		if yes {
			slots = []string{"2/ask", "2/off", "2/later"} // the last wasn't on the list
		}
		if err := e.AnswerOldChoices(ctx, slots); err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{true: UpdateAuto, false: UpdateAsk}[yes]
		if l := names(e); len(l) != 0 || named(t, e, "2/ask").Mode != want || named(t, e, "2/later").Mode != UpdateAsk || e.updateChoices(ctx)["2/gone"].Mode != UpdateOff {
			t.Errorf("yes %v: listed %v, %+v", yes, l, e.updateChoices(ctx))
		}
	}
	// A stack goes by what its apps were set to, and is switched as one.
	_, e := newNotes(t, &dockStack{})
	e.st.SetKV(ctx, appUpdateSettingsKV, `{"2/app":{"mode":"ask"}}`)
	look(t, e)
	if u := notes(t, e); u.Mode != UpdateAsk || !slices.Equal(names(e), []string{"notes"}) {
		t.Fatalf("%s %v", u.Mode, names(e))
	}
	if err := e.AnswerOldChoices(ctx, []string{"2/stack:7"}); err != nil || notes(t, e).Mode != UpdateAuto || len(names(e)) != 0 {
		t.Errorf("%v %s", err, notes(t, e).Mode)
	}
}

func TestUnmix(t *testing.T) {
	var out, errs strings.Builder
	if err := unmix(strings.NewReader(frame(1, "a")+frame(2, "b")+frame(1, "c")), &out, &errs); err != nil || out.String() != "ac" || errs.String() != "b" {
		t.Error(err, out.String(), errs.String())
	}
	for _, s := range []string{frame(1, "abc")[:9], "\x01\x00", "plain text, not framed"} {
		if unmix(strings.NewReader(s), io.Discard, io.Discard) == nil {
			t.Errorf("%q was taken for whole", s)
		}
	}
	if err := unmix(strings.NewReader(frame(1, "abc")), writerFunc(func([]byte) (int, error) { return 0, errors.New("full") }), io.Discard); err == nil || err.Error() != "full" {
		t.Error(err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
