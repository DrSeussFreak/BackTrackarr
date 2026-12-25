package core

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Everything may update by itself. Some things need more care than a restart:
// databases (updatedb.go), Plex, whatever other apps are reached through, and
// BackTrackarr itself.

const (
	careSelf = "self" // BackTrackarr: last, after everything else
	careDB   = "db"   // backed up first, and put back when the new one won't start
	carePlex = "plex" // when nobody is watching or recording
	careNet  = "net"  // other apps are reached through it: at a quiet hour
)

// The quiet hours, by the server's own clock.
const quietFrom, quietTo = 3, 5

var updClock = time.Now // set in tests

func quietNow() bool { h := updClock().Hour(); return h >= quietFrom && h < quietTo }

func hasAny(s string, words ...string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(s, w) })
}

// careOf is the care an image needs, by its name.
func careOf(image string) string {
	b := imageBase(image)
	switch {
	case image == "":
		return ""
	case strings.Contains(b, "backtrackarr"):
		return careSelf
	case dbKind(image, imageConfig{}) != "":
		return careDB
	case b == "plex" || strings.Contains(b, "pms-docker"):
		return carePlex
	case hasAny(b, "swag", "nginx", "traefik", "caddy", "haproxy", "cloudflared", "tailscale", "wireguard", "gluetun", "openvpn", "socket-proxy", "pihole", "adguard", "unbound"):
		return careNet
	}
	return ""
}

func (u AppUpdate) care() string {
	if u.DB != "" {
		return careDB
	}
	return careOf(u.Image)
}

// needs reports whether anything updated with it needs this care.
func (u UpdateUnit) needs(care string) bool {
	if !u.IsStack() {
		return u.care() == care
	}
	return slices.ContainsFunc(u.Apps, func(a AppUpdate) bool { return a.care() == care })
}

// Care says how its update is handled, "" for an ordinary restart.
func (u UpdateUnit) Care() string {
	var l []string
	if u.needs(careSelf) {
		l = append(l, "This is BackTrackarr itself. It goes last, and is away for a minute.")
	}
	if u.needs(careDB) {
		if u.Many() {
			var dbs []string
			for _, a := range u.Apps {
				if a.care() == careDB {
					dbs = append(dbs, a.Name)
				}
			}
			l = append(l, "It has a database in it ("+andList(dbs)+"), which is backed up first.")
		} else {
			l = append(l, "A database. It is backed up first.")
		}
	}
	if u.needs(carePlex) {
		l = append(l, "It waits until nobody is watching or recording on Plex.")
	}
	if u.needs(careNet) {
		l = append(l, "Other apps are reached through it. By itself, it only updates between 3 and 5 at night.")
	}
	return strings.Join(l, " ")
}

// notYet says what an automatic update still waits for, "" when it may go.
// Someone's own yes doesn't wait for the night.
func (e *Engine) notYet(ctx context.Context, u UpdateUnit) string {
	if u.Approved != "" || !u.needs(careNet) {
		return ""
	}
	if !quietNow() {
		return "for the night, between 3 and 5"
	}
	if e.plex != nil { // someone may be watching from outside, through it
		if why, err := e.watching(ctx); err == nil {
			return why
		}
	}
	return ""
}

// ---------- the switch to automatic ----------

// OldChoices is everything set to Ask me first or Off from before automatic
// was the normal setting. The page asks once whether to switch them.
func (e *Engine) OldChoices(ctx context.Context) []UpdateUnit {
	var out []UpdateUnit
	for _, u := range e.UpdateUnits(ctx) {
		if u.Old && u.Mode != UpdateAuto && u.ByHand == "" {
			out = append(out, u)
		}
	}
	return out
}

// AnswerOldChoices sets the given ones to automatic, or none, and doesn't ask again.
func (e *Engine) AnswerOldChoices(ctx context.Context, slots []string) error {
	old := map[string]bool{}
	for _, u := range e.OldChoices(ctx) {
		old[u.Slot] = true
	}
	e.updMu.Lock()
	defer e.updMu.Unlock()
	m := e.updateChoices(ctx)
	for _, s := range slots {
		if old[s] { // only what was on the list
			c := m[s]
			c.Mode = UpdateAuto
			m[s] = c
		}
	}
	for k, c := range m {
		c.Seen = true
		m[k] = c
	}
	b, _ := json.Marshal(m)
	return e.st.SetKV(ctx, appUpdateSettingsKV, string(b))
}

// ---------- which database, and its major version ----------

const (
	dbPostgres = "postgres"
	dbMySQL    = "mysql"
	dbMongo    = "mongo"
	dbRedis    = "redis"
	dbOther    = "other" // there is no way to back it up from here
)

// dbKind tells a database by its image, "" for anything else.
func dbKind(ref string, c imageConfig) string {
	b := imageBase(ref)
	switch {
	case hasAny(b, "backup", "exporter", "express", "commander", "insight", "admin"): // tools beside a database
		return ""
	case hasAny(b, "postgres", "postgis", "pgvecto", "timescale"):
		return dbPostgres
	case hasAny(b, "mariadb", "mysql", "percona"):
		return dbMySQL
	case strings.Contains(b, "mongo"):
		return dbMongo
	case hasAny(b, "redis", "valkey"):
		return dbRedis
	case hasAny(b, "influxdb", "elasticsearch", "opensearch", "couchdb"):
		return dbOther
	case c.env("PG_MAJOR") != "" && c.env("PGDATA") != "": // built on Postgres, under its own name
		return dbPostgres
	}
	return ""
}

func (c imageConfig) env(name string) string {
	for _, e := range c.Config.Env {
		if v, ok := strings.CutPrefix(e, name+"="); ok {
			return v
		}
	}
	return ""
}

var majorOf = regexp.MustCompile(`^(?:\d+:)?v?(\d+)(?:\.(\d+))?`)

// dbMajor is the version within which a database's files stay the same: 17 for
// Postgres and Redis, 11.4 for MariaDB, MySQL and MongoDB. "" when not known.
func dbMajor(kind, ref string, c imageConfig) string {
	_, _, tag := splitImage(ref)
	l := []string{tag, c.version(ref)} // a tag such as 17-alpine can't leave 17
	switch kind {
	case dbPostgres:
		l = append([]string{c.env("PG_MAJOR"), c.env("PG_VERSION")}, l...)
	case dbMySQL:
		l = append([]string{c.env("MARIADB_VERSION"), c.env("MYSQL_VERSION")}, l...)
	case dbMongo:
		l = append([]string{c.env("MONGO_VERSION"), c.env("MONGO_MAJOR")}, l...)
	case dbRedis:
		l = append([]string{c.env("REDIS_VERSION"), c.env("VALKEY_VERSION")}, l...)
	}
	for _, v := range l {
		switch m := majorOf.FindStringSubmatch(v); {
		case m == nil:
		case kind != dbMySQL && kind != dbMongo:
			return m[1]
		case m[2] != "":
			return m[1] + "." + m[2]
		}
	}
	return ""
}

// newMajor says why a Postgres can't take the newer image: its files are of
// another major version, and the new one would refuse them.
func (u AppUpdate) newMajor() string {
	if u.DB != dbPostgres || !u.Ready() || u.Major == "" || u.LMajor == "" || u.Major == u.LMajor {
		return ""
	}
	return "Its tag now gives PostgreSQL " + u.LMajor + ", and this database is " + u.Major + ". It would not start, so it is left alone. To keep getting updates, change the tag in Portainer to one that stays on " + u.Major + "."
}

var errNoWay = errors.New("BackTrackarr can't back up this kind of database")
