package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// schemaVersion is stored in PRAGMA user_version. Bump it and add a step to
// migrate() whenever an existing table changes; schema.sql then only needs
// to describe the latest shape (CREATE ... IF NOT EXISTS adds new tables and
// indexes on its own).
//
//	1: first release (movies and episodes)
//	2: music (media.album, media.mbid, 'track' kind) and private plays
//	3: recs.providers (where to stream a recommendation)
//	4: sign-in tables (sessions, TOTP, recovery codes, passkeys, API tokens);
//	   new tables only, created by schema.sql
//	5: settings saved from the web UI; new table only, created by schema.sql
//	6: books, audiobooks and games (shelf_items, shelf_events); new tables
//	   only, created by schema.sql
//	7: import_extras (watchlists, lists and more from imports); new table only
//	8: sessions.player and source (Now Playing), auto-delete tables
//	13: autodelete_rules.grace_hours: each title's own wait is in hours, not days
//	14: plays.product and sessions.product: the player app (e.g. Plezy) from Plex sessions
//	15: autodelete_rules.grace_minutes: waits are in minutes; once, every ticked title's wait became 5 minutes
//	16: autodelete_rules.whole_series: remove the whole show once every episode is watched
//	17: autodelete_rules.keep_last: a show's newest episodes that always stay
const schemaVersion = 17

func hasTable(db *sql.DB, name string) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0, err
}

func hasColumn(db *sql.DB, table, col string) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`, table, col).Scan(&n)
	return n > 0, err
}

// migrate upgrades a database written by an older version, in place and
// without losing data. A fresh database is left for schema.sql to create.
func migrate(db *sql.DB) error {
	var ver int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil {
		return err
	}
	exists, err := hasTable(db, "media")
	if err != nil || !exists {
		return err
	}
	if ver == 0 {
		// Version 0 means "unknown": databases made before versioning. The
		// columns tell which release wrote it.
		ver = 1
		if ok, err := hasColumn(db, "media", "mbid"); err != nil {
			return err
		} else if ok {
			ver = 2
		}
	}
	if ver < 2 {
		if err := migrateV2(db); err != nil {
			return fmt.Errorf("to version 2: %w", err)
		}
	}
	if ver < 3 {
		if err := addColumn(db, "recs", "providers", "TEXT"); err != nil {
			return fmt.Errorf("to version 3: %w", err)
		}
	}
	if ver < 8 {
		for _, col := range []string{"player", "source"} {
			if err := addColumn(db, "sessions", col, "TEXT"); err != nil {
				return fmt.Errorf("to version 8: %w", err)
			}
		}
	}
	if ver < 9 {
		if err := addColumn(db, "rec_runs", "error_detail", "TEXT"); err != nil {
			return fmt.Errorf("to version 9: %w", err)
		}
	}
	if ver < 10 {
		if err := addColumn(db, "rec_ignores", "reason", "TEXT"); err != nil {
			return fmt.Errorf("to version 10: %w", err)
		}
	}
	if ver < 11 {
		for _, col := range [][2]string{{"overview", "TEXT"}, {"because", "TEXT"}, {"tmdb_rating", "REAL"}, {"tmdb_votes", "INTEGER"},
			{"imdb_rating", "REAL"}, {"imdb_votes", "INTEGER"}, {"rt", "TEXT"}, {"detail_at", "INTEGER"}} {
			if err := addColumn(db, "recs", col[0], col[1]); err != nil {
				return fmt.Errorf("to version 11: %w", err)
			}
		}
	}
	if ver < 12 {
		if err := addColumn(db, "ratings", "source", "TEXT"); err != nil {
			return fmt.Errorf("to version 12: %w", err)
		}
	}
	if ver < 13 {
		// Waits were whole days. Carry each one over as the same length in hours.
		had, err := hasColumn(db, "autodelete_rules", "grace_hours")
		if err != nil {
			return fmt.Errorf("to version 13: %w", err)
		}
		if err := addColumn(db, "autodelete_rules", "grace_hours", "INTEGER NOT NULL DEFAULT 24"); err != nil {
			return fmt.Errorf("to version 13: %w", err)
		}
		if ok, _ := hasTable(db, "autodelete_rules"); ok && !had {
			if _, err := db.Exec(`UPDATE autodelete_rules SET grace_hours = grace_days * 24`); err != nil {
				return fmt.Errorf("to version 13: %w", err)
			}
		}
	}
	if ver < 14 {
		for _, table := range []string{"plays", "sessions"} {
			if err := addColumn(db, table, "product", "TEXT"); err != nil {
				return fmt.Errorf("to version 14: %w", err)
			}
		}
	}
	if ver < 15 {
		// Waits are in minutes now. Each carries over at the same length,
		// except that every title ticked at the time was asked to go to 5
		// minutes, once. Later changes are the user's own.
		if err := addColumn(db, "autodelete_rules", "grace_minutes", "INTEGER NOT NULL DEFAULT 60"); err != nil {
			return fmt.Errorf("to version 15: %w", err)
		}
		if ok, _ := hasTable(db, "autodelete_rules"); ok {
			if _, err := db.Exec(`UPDATE autodelete_rules SET grace_minutes = CASE WHEN enabled=1 THEN 5 ELSE grace_hours * 60 END`); err != nil {
				return fmt.Errorf("to version 15: %w", err)
			}
		}
	}
	if ver < 16 {
		if err := addColumn(db, "autodelete_rules", "whole_series", "INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("to version 16: %w", err)
		}
	}
	if ver < 17 {
		if err := addColumn(db, "autodelete_rules", "keep_last", "INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("to version 17: %w", err)
		}
	}
	return nil
}

// migrateV2 rebuilds the media table (SQLite can't change a CHECK
// constraint in place) and adds plays.private.
func migrateV2(db *sql.DB) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx) // PRAGMA foreign_keys applies per connection
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `PRAGMA foreign_keys=ON`)

	create := strings.SplitN(schema, ";\n", 2)[0]
	if !strings.HasPrefix(create, "CREATE TABLE IF NOT EXISTS media (") {
		return fmt.Errorf("schema.sql must start with the media table")
	}
	create = strings.Replace(create, "media (", "media_v2 (", 1)
	const cols = `id,kind,title,year,show_title,season,episode,duration_s,imdb,tmdb,tvdb,trakt,
		show_imdb,show_tmdb,show_tvdb,show_trakt,plex_guid,plex_key,updated_at`
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DROP TABLE IF EXISTS media_v2`,
		create,
		`INSERT INTO media_v2 (` + cols + `) SELECT ` + cols + ` FROM media`,
		`DROP TABLE media`,
		`ALTER TABLE media_v2 RENAME TO media`,
		`ALTER TABLE plays ADD COLUMN private INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%w\n%s", err, q)
		}
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	bad := rows.Next()
	rows.Close()
	if bad {
		return fmt.Errorf("foreign key check failed after rebuilding media")
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA user_version = 2`); err != nil {
		return err
	}
	return tx.Commit()
}

// addColumn adds a column if the table exists and doesn't have it yet.
func addColumn(db *sql.DB, table, col, def string) error {
	if ok, err := hasTable(db, table); err != nil || !ok {
		return err
	}
	if ok, err := hasColumn(db, table, col); err != nil || ok {
		return err
	}
	_, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + def)
	return err
}
