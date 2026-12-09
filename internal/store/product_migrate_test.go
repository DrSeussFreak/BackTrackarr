package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// A version 13 database gets plays.product and sessions.product, and keeps
// its plays.
func TestMigrateAddsPlayerProduct(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	raw, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "backtrackarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`ALTER TABLE plays DROP COLUMN product`, `ALTER TABLE sessions DROP COLUMN product`,
		`INSERT INTO media(id,kind,title,year,updated_at) VALUES (7,'movie','Heat',1995,0)`,
		`INSERT INTO plays(media_id,user,watched_at,source,player) VALUES (7,'alice',1000,'plex-poll','Den')`,
		`PRAGMA user_version = 13`} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	raw.Close()

	st, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range []string{"plays", "sessions"} {
		if ok, err := hasColumn(st.DB, table, "product"); err != nil || !ok {
			t.Fatalf("%s.product missing after migration: %v", table, err)
		}
	}
	ctx := context.Background()
	if _, err := st.RecordPlayOn(ctx, 7, "alice", time.Unix(100000, 0), "plex-poll", "Office TV", "Plezy", false); err != nil {
		t.Fatal(err)
	}
	rows, err := st.MediaPlays(ctx, 7, "alice")
	if err != nil || len(rows) != 2 {
		t.Fatalf("plays: %+v %v", rows, err)
	}
	for _, r := range rows {
		if want := map[string]string{"Den": "", "Office TV": "Plezy"}[r.Player]; r.Product != want {
			t.Fatalf("%s: product %q", r.Player, r.Product)
		}
	}
}
