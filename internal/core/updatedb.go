package core

import (
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// A database is backed up before its update by running its own backup program
// inside its container, through Portainer. What that prints is kept beside
// BackTrackarr's own backups, encrypted when those are. When the new version
// doesn't start, its image's name is pointed back at the old one, and
// Portainer makes the container again from that. That works because the files
// of one major version can be read by every build of it.

const dbBackupsKeep = 3 // for each database

// These are shorter in tests.
var dbBackupWait = 3 * time.Hour

// inShell gives the scripts below val NAME: what NAME holds, or the file NAME_FILE.
const inShell = `val() { eval "v=\${$1:-}; f=\${$1_FILE:-}"; if [ -z "$v" ] && [ -n "$f" ]; then v=$(cat "$f"); fi; printf %s "$v"; }
`

const mysqlPassword = `MYSQL_PWD=$(val MARIADB_ROOT_PASSWORD); [ -n "$MYSQL_PWD" ] || MYSQL_PWD=$(val MYSQL_ROOT_PASSWORD); export MYSQL_PWD
`

const redisPassword = `p=$(val REDIS_PASSWORD); [ -n "$p" ] || p=$(val VALKEY_PASSWORD)
if [ -z "${REDISCLI_AUTH:-}" ] && [ -n "$p" ]; then export REDISCLI_AUTH="$p"; fi
c=redis-cli; command -v $c >/dev/null || c=valkey-cli
`

// dbTool is how one kind of database is backed up, and asked whether it runs.
type dbTool struct {
	ext, dump, ping string
	begins, ends    []string // what a whole backup begins and ends with
}

var dbTools = map[string]dbTool{
	dbPostgres: {ext: "sql", ends: []string{"PostgreSQL database cluster dump complete"},
		dump: inShell + `u=$(val POSTGRES_USER); PGPASSWORD=$(val POSTGRES_PASSWORD); export PGPASSWORD
exec pg_dumpall -w -U "${u:-postgres}"`,
		ping: `pg_isready -q`},
	dbMySQL: {ext: "sql", ends: []string{"-- Dump completed"},
		dump: inShell + mysqlPassword + `d=mariadb-dump; command -v $d >/dev/null || d=mysqldump
exec $d -uroot --all-databases --single-transaction --routines --events --triggers`,
		ping: inShell + mysqlPassword + `d=mariadb-admin; command -v $d >/dev/null || d=mysqladmin
exec $d -uroot ping`},
	dbMongo: {ext: "archive",
		dump: inShell + `u=$(val MONGO_INITDB_ROOT_USERNAME); p=$(val MONGO_INITDB_ROOT_PASSWORD)
if [ -n "$u" ]; then exec mongodump --quiet --archive --username "$u" --password "$p" --authenticationDatabase admin; fi
exec mongodump --quiet --archive`,
		ping: `mongosh --quiet --eval 1 || mongo --quiet --eval 1`},
	dbRedis: {ext: "rdb", begins: []string{"REDIS", "VALKEY"},
		dump: inShell + redisPassword + `t=$(mktemp) || exit 1
$c --rdb "$t" >&2 && cat "$t"; r=$?; rm -f "$t"; exit $r`,
		ping: inShell + redisPassword + `exec $c ping`},
}

// boxDetails is what is read of a container's settings. Its variables hold
// passwords, so they aren't.
type boxDetails struct {
	Image  string
	Config struct{ Cmd []string }
	Mounts []struct{ Type, Name string }
}

func (p *portainer) details(ctx context.Context, c runningContainer) (d boxDetails, err error) {
	err = p.call(ctx, 20*time.Second, http.MethodGet, dockerPath(c.Env, "containers/"+url.PathEscape(c.ID)+"/json"), nil, &d)
	return d, err
}

var noName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// loose: its files are in a volume without a name, which a new container doesn't get.
func (d boxDetails) loose() bool {
	return slices.ContainsFunc(d.Mounts, func(m struct{ Type, Name string }) bool { return m.Type == "volume" && noName.MatchString(m.Name) })
}

// redisAuth is the password a Redis was started with on its command line.
func (d boxDetails) redisAuth() []string {
	words := strings.Fields(strings.Join(d.Config.Cmd, " "))
	for i, w := range words {
		if w == "--requirepass" && i+1 < len(words) {
			if v := strings.Trim(words[i+1], `"'`); !strings.Contains(v, "$") {
				return []string{"REDISCLI_AUTH=" + v}
			}
		}
	}
	return nil
}

// exec runs a script in a container and writes what it prints to out.
func (p *portainer) exec(ctx context.Context, c runningContainer, wait time.Duration, env []string, script string, out io.Writer) error {
	var made struct {
		ID string `json:"Id"`
	}
	in := map[string]any{"AttachStdout": true, "AttachStderr": true, "Cmd": []string{"sh", "-c", script}}
	if len(env) > 0 {
		in["Env"] = env
	}
	if err := p.call(ctx, time.Minute, http.MethodPost, dockerPath(c.Env, "containers/"+url.PathEscape(c.ID)+"/exec"), in, &made); err != nil {
		if errors.Is(err, errNotFound) {
			err = errors.New("Portainer couldn't run anything in it")
		}
		return err
	}
	var said lastBytes
	at := dockerPath(c.Env, "exec/"+url.PathEscape(made.ID))
	if err := p.send(ctx, wait, http.MethodPost, at+"/start", nil, map[string]bool{"Detach": false, "Tty": false},
		func(r io.Reader) error { return unmix(r, out, &said) }); err != nil {
		return err
	}
	for try := 0; ; try++ {
		var end struct {
			Running  bool
			ExitCode *int
		}
		if err := p.call(ctx, 20*time.Second, http.MethodGet, at+"/json", nil, &end); err != nil {
			return err
		}
		switch {
		case !end.Running && end.ExitCode != nil && *end.ExitCode == 0:
			return nil
		case !end.Running && end.ExitCode != nil:
			why := strings.TrimSpace(string(said.b))
			if i := strings.LastIndexByte(why, '\n'); i >= 0 {
				why = why[i+1:]
			}
			return errors.New(firstNonEmpty(strings.TrimSuffix(truncate(why, 200), "."), fmt.Sprintf("it ended with code %d", *end.ExitCode)))
		case try == 10:
			return errors.New("Portainer didn't say how it ended")
		}
		if err := sleepCtx(ctx, appUpdatePoll/3); err != nil {
			return err
		}
	}
}

// unmix takes Docker's answer apart: each piece says whether it was printed
// normally or as an error, and how long it is.
func unmix(r io.Reader, out, errs io.Writer) error {
	var head [8]byte
	for {
		if _, err := io.ReadFull(r, head[:]); err == io.EOF {
			return nil
		} else if err != nil {
			return errors.New("the connection was lost halfway")
		}
		to := out
		switch {
		case head[0] > 2 || head[1]|head[2]|head[3] != 0:
			return errors.New("Portainer answered in a way BackTrackarr doesn't know")
		case head[0] == 2:
			to = errs
		}
		n := int64(binary.BigEndian.Uint32(head[4:]))
		if got, err := io.CopyN(to, r, n); err == io.EOF || got < n && errors.Is(err, io.ErrUnexpectedEOF) {
			return errors.New("the connection was lost halfway")
		} else if err != nil {
			return err
		}
	}
}

// lastBytes keeps the end of what is written to it.
type lastBytes struct{ b []byte }

func (l *lastBytes) Write(p []byte) (int, error) {
	l.b = append(l.b, p[max(0, len(p)-512):]...)
	l.b = slices.Clone(l.b[max(0, len(l.b)-512):])
	return len(p), nil
}

// dumpCheck passes a backup on, sees that it is whole, and stops before the
// disk is full: BackTrackarr's own database is on it too.
type dumpCheck struct {
	to    io.Writer
	free  func() int64
	n     int64
	asked int64
	first []byte
	last  lastBytes
}

func (d *dumpCheck) Write(p []byte) (int, error) {
	if d.n == 0 || d.n-d.asked > 32<<20 {
		d.asked = d.n
		if f := d.free(); f >= 0 && f < lowDiskMinimum {
			return 0, errors.New("there is too little room left on BackTrackarr's disk")
		}
	}
	if len(d.first) < 16 {
		d.first = append(d.first, p[:min(len(p), 16)]...)
	}
	_, _ = d.last.Write(p)
	n, err := d.to.Write(p)
	d.n += int64(n)
	return n, err
}

func (d *dumpCheck) whole(t dbTool) error {
	fits := func(s string, l []string, f func(string, string) bool) bool {
		return len(l) == 0 || slices.ContainsFunc(l, func(w string) bool { return f(s, w) })
	}
	if d.n == 0 || !fits(string(d.first), t.begins, strings.HasPrefix) || !fits(string(d.last.b), t.ends, strings.Contains) {
		return errors.New("the backup wasn't complete")
	}
	return nil
}

// ---------- the kept backups ----------

// DatabaseBackup is a database's backup, made before an update.
type DatabaseBackup struct {
	Name string // the file
	Of   string // "media-1.joplin_db"
	Made int64
	Size int64
}

var dbBackupName = regexp.MustCompile(`^([A-Za-z0-9._-]+)-(\d{8}-\d{6})\.(?:sql|archive|rdb)\.gz(?:\.btseal)?$`)

func (e *Engine) databaseDir() string { return filepath.Join(e.st.BackupsDir(), "databases") }

// DatabaseBackups lists the databases' backups, newest first.
func (e *Engine) DatabaseBackups() []DatabaseBackup {
	files, _ := os.ReadDir(e.databaseDir())
	var out []DatabaseBackup
	for _, f := range files {
		m := dbBackupName.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		at, err := time.ParseInLocation(playlistTimeLayout, m[2], time.Local)
		info, ierr := f.Info()
		if err != nil || ierr != nil {
			continue
		}
		out = append(out, DatabaseBackup{Name: f.Name(), Of: m[1], Made: at.Unix(), Size: info.Size()})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Made > out[b].Made })
	return out
}

// ReadDatabaseBackup hands use a kept backup, as a .gz file.
func (e *Engine) ReadDatabaseBackup(name string, use func(io.Reader) error) error {
	if !dbBackupName.MatchString(name) {
		return errors.New("no such backup")
	}
	return e.st.ReadPrivateFile(filepath.Join(e.databaseDir(), name), use)
}

var notInNames = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// saveDatabase backs up a running database and returns the file's name.
func (e *Engine) saveDatabase(ctx context.Context, p *portainer, c runningContainer, kind string, env []string) (string, error) {
	t, ok := dbTools[kind]
	if !ok {
		return "", errNoWay
	}
	if !c.running() {
		return "", errors.New("it isn't running")
	}
	of := notInNames.ReplaceAllString(c.EnvName+"."+c.Name, "_")
	name := of + "-" + time.Now().Format(playlistTimeLayout) + "." + t.ext + ".gz" + e.st.PrivateExt()
	err := e.st.WritePrivateFile(filepath.Join(e.databaseDir(), name), func(w io.Writer) error {
		z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		d := &dumpCheck{to: z, free: e.st.FreeSpace}
		if err := p.exec(ctx, c, dbBackupWait, env, t.dump, d); err != nil {
			return err
		}
		if err := d.whole(t); err != nil {
			return err
		}
		return z.Close()
	})
	if err != nil {
		return "", err
	}
	n := 0
	for _, b := range e.DatabaseBackups() {
		if b.Of != of {
			continue
		}
		if n++; n > dbBackupsKeep {
			os.Remove(filepath.Join(e.databaseDir(), b.Name))
		}
	}
	return name, nil
}

// ---------- during an update ----------

// guardedDB is a database in an update, as it was before.
type guardedDB struct {
	c        runningContainer
	kind     string
	l        imageLook
	image    string // the id of the image it ran
	env      []string
	loose    bool
	file     string // its backup
	answered bool   // it could be asked whether it runs
}

func (d guardedDB) moves() bool { return d.l.Newer != "" }

// dbGuard looks after the databases in one update.
type dbGuard struct {
	e   *Engine
	p   *portainer
	dbs []*guardedDB
}

// add takes note of a container, when it is a database.
func (g *dbGuard) add(ctx context.Context, c runningContainer, l imageLook) error {
	kind := dbKind(l.Ref, l.like)
	if kind == "" {
		return nil
	}
	in, err := g.p.details(ctx, c)
	if err != nil {
		return err
	}
	d := &guardedDB{c: c, kind: kind, l: l, image: in.Image, loose: in.loose()}
	if kind == dbRedis {
		d.env = in.redisAuth()
	}
	g.dbs = append(g.dbs, d)
	return nil
}

// majors compares each database with its new image, once that is on the
// server. never: it can't work. Otherwise it only needs someone's yes.
func (g *dbGuard) majors(ctx context.Context) (why string, never bool) {
	for _, d := range g.dbs {
		if !d.moves() || d.kind == dbOther { // which asks anyway: it has no backup
			continue
		}
		_, im, err := g.p.localImage(ctx, d.c.Env, d.l.Ref)
		was, now := dbMajor(d.kind, d.l.Ref, d.l.like), dbMajor(d.kind, d.l.Ref, im)
		switch {
		case err != nil || was == "" || now == "":
			why = "BackTrackarr can't tell whether " + d.c.Name + " stays on the same major version."
		case was == now:
			continue
		case d.kind == dbPostgres:
			return d.c.Name + ": " + AppUpdate{DB: d.kind, Digest: d.l.Newer, Major: was, LMajor: now}.newMajor(), true
		default:
			why = d.c.Name + " would go from version " + was + " to " + now + ", and can't go back after that."
		}
	}
	return why, false
}

// save backs up the databases. One that stays as it is still gets a backup,
// because the apps beside it may change what is in it; caches don't.
func (g *dbGuard) save(ctx context.Context, say func(string)) (why string) {
	for _, d := range g.dbs {
		if !d.moves() && (!d.c.running() || d.kind == dbRedis || d.kind == dbOther) {
			continue
		}
		say("Backing up the database " + d.c.Name + " first")
		file, err := g.e.saveDatabase(ctx, g.p, d.c, d.kind, d.env)
		if err != nil {
			why = d.c.Name + " couldn't be backed up first: " + strings.TrimSuffix(plainPortainerError(err), ".") + "."
			g.e.log.Warn("database not backed up", "database", d.c.Name, "err", err)
			continue
		}
		d.file = file
		d.answered = g.ping(ctx, d.c, d)
		g.e.log.Info("database backed up", "database", d.c.Name, "file", file)
	}
	return why
}

func (g *dbGuard) saved() bool {
	return slices.ContainsFunc(g.dbs, func(d *guardedDB) bool { return d.file != "" })
}

func (g *dbGuard) ping(ctx context.Context, c runningContainer, d *guardedDB) bool {
	t, ok := dbTools[d.kind]
	return ok && g.p.exec(ctx, c, time.Minute, d.env, t.ping, io.Discard) == nil
}

// tagBack points the images' names at the old images again, so that nothing
// started later on the server gets the new one.
func (g *dbGuard) tagBack(ctx context.Context, l []*guardedDB) error {
	var bad error
	for _, d := range l {
		if !d.moves() {
			continue
		}
		if err := g.p.tag(ctx, d.c.Env, d.image, d.l.Ref); err != nil {
			g.e.log.Warn("image not set back", "database", d.c.Name, "err", err)
			bad = err
		}
	}
	return bad
}

// tag gives an image on a server the name ref.
func (p *portainer) tag(ctx context.Context, env int, image, ref string) error {
	name, tag := ref, "latest"
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		name, tag = ref[:i], ref[i+1:]
	}
	q := url.Values{"repo": {name}, "tag": {tag}}
	return p.call(ctx, time.Minute, http.MethodPost, dockerPath(env, "images/"+url.PathEscape(image)+"/tag?"+q.Encode()), nil, nil)
}

// down is the updated databases that don't run as they should now.
func (g *dbGuard) down(ctx context.Context, all []runningContainer) (bad []*guardedDB) {
	for _, d := range g.dbs {
		if !d.moves() {
			continue
		}
		i := slices.IndexFunc(all, func(c runningContainer) bool { return c.Ref() == d.c.Ref() })
		if i < 0 || !all[i].running() || strings.Contains(all[i].Status, "health: starting") || strings.Contains(all[i].Status, "unhealthy") ||
			d.answered && !g.ping(ctx, all[i], d) {
			bad = append(bad, d)
		}
	}
	return bad
}

// settle waits until the databases run, twice in a row, and says which don't.
func (g *dbGuard) settle(ctx context.Context, list func(context.Context) ([]runningContainer, error)) (bad []*guardedDB) {
	for good, end := 0, time.Now().Add(appReturnWait); good < 2 && time.Now().Before(end); {
		if sleepCtx(ctx, appUpdatePoll) != nil {
			break
		}
		all, err := list(ctx)
		if err != nil {
			good = 0
			continue
		}
		if bad = g.down(ctx, all); len(bad) > 0 {
			good = 0
		} else {
			good++
		}
	}
	return bad
}

// putBack brings the old version of the databases back. again has Portainer
// make their containers anew, without downloading. It says how that went.
func (g *dbGuard) putBack(ctx context.Context, bad []*guardedDB, again func() error, list func(context.Context) ([]runningContainer, error)) string {
	var names, files []string
	for _, d := range bad {
		names = append(names, d.c.Name)
		if d.file != "" {
			files = append(files, d.file)
		}
	}
	g.e.log.Warn("the new version didn't start; putting the old one back", "databases", names)
	err := g.tagBack(ctx, bad)
	if err == nil {
		if err = again(); err != nil {
			g.e.log.Warn("not put back in one go", "databases", names, "err", err)
		}
		still := g.settle(ctx, list)
		all, lerr := list(ctx)
		err = lerr
		for _, d := range bad {
			i := slices.IndexFunc(all, func(c runningContainer) bool { return c.Ref() == d.c.Ref() })
			if i < 0 || slices.Contains(still, d) {
				err = errors.New("not running")
			} else if in, derr := g.p.details(ctx, all[i]); derr != nil || in.Image != d.image {
				err = errors.New("not the old image")
			}
		}
	}
	text := "The new version of " + andList(names) + " didn't start properly, so the old one was put back, and it runs."
	if err != nil {
		text = "The new version of " + andList(names) + " didn't start properly, and the old one couldn't be put back. Open Portainer and look at it now."
	}
	if len(files) > 0 {
		text += " Its data was backed up just before, in " + andList(files) + "."
	}
	return text
}
