package core

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The scripts run in a real shell, with stand-ins for the databases' own
// programs that print how they were called.
func TestDatabaseScripts(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no shell here")
	}
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("from file\n"), 0o600)
	const says = `echo "$0 $* pw=$PGPASSWORD$MYSQL_PWD$REDISCLI_AUTH" | sed 's#^[^ ]*/##'`
	for _, c := range []struct {
		name, kind string
		programs   map[string]string
		env        []string
		want       string
		fails      bool
	}{
		{name: "postgres", kind: dbPostgres, programs: map[string]string{"pg_dumpall": says}, env: []string{"POSTGRES_USER=joplin", "POSTGRES_PASSWORD_FILE=" + secret}, want: "pg_dumpall -w -U joplin pw=from file"},
		{name: "postgres, as it comes", kind: dbPostgres, programs: map[string]string{"pg_dumpall": says}, want: "pg_dumpall -w -U postgres pw="},
		{name: "postgres fails", kind: dbPostgres, programs: map[string]string{"pg_dumpall": "exit 3"}, fails: true},
		{name: "mariadb", kind: dbMySQL, programs: map[string]string{"mariadb-dump": says}, env: []string{"MYSQL_ROOT_PASSWORD=a b$c"}, want: "mariadb-dump -uroot --all-databases --single-transaction --routines --events --triggers pw=a b$c"},
		{name: "mysql", kind: dbMySQL, programs: map[string]string{"mysqldump": says}, env: []string{"MARIADB_ROOT_PASSWORD=x"}, want: "mysqldump -uroot --all-databases --single-transaction --routines --events --triggers pw=x"},
		{name: "mongo", kind: dbMongo, programs: map[string]string{"mongodump": says}, env: []string{"MONGO_INITDB_ROOT_USERNAME=me", "MONGO_INITDB_ROOT_PASSWORD=p w"}, want: "mongodump --quiet --archive --username me --password p w --authenticationDatabase admin pw="},
		{name: "mongo, open", kind: dbMongo, programs: map[string]string{"mongodump": says}, want: "mongodump --quiet --archive pw="},
		{name: "redis", kind: dbRedis, programs: map[string]string{"redis-cli": `echo "REDIS $REDISCLI_AUTH" > "$2"; echo noise`}, env: []string{"REDIS_PASSWORD=x"}, want: "REDIS x"},
		{name: "valkey", kind: dbRedis, programs: map[string]string{"valkey-cli": `echo VALKEY${REDISCLI_AUTH+set} > "$2"`}, want: "VALKEY"},
		{name: "redis fails", kind: dbRedis, programs: map[string]string{"redis-cli": "echo NOAUTH; exit 1"}, fails: true},
	} {
		bin := t.TempDir()
		for n, body := range c.programs {
			if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("sh", "-c", dbTools[c.kind].dump)
		cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin", "TMPDIR=" + bin}, c.env...)
		var out bytes.Buffer
		cmd.Stdout = &out
		err := cmd.Run()
		if got := strings.TrimSpace(out.String()); (err != nil) != c.fails || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}
