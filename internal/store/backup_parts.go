package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DrSeussFreak/BackTrackarr/internal/sevenzip"
	"github.com/DrSeussFreak/BackTrackarr/internal/vault"
)

// A backup can hold everything (the default) or only some parts. A partial
// backup is still a whole copy of the database, with the tables of the parts
// left out emptied and a backup_parts table naming the parts it holds. Its
// file name says so too ("backtrackarr-20261209-040000-only-history-ratings.7z"),
// so the list can label it even after the checks are forgotten.
//
// Restoring a partial backup replaces only its parts, inside one
// transaction: everything else in the database stays as it is.

// BackupPart is one part of the data a backup can hold on its own.
type BackupPart struct {
	Key, Name string
	short     string // as it reads in a list of parts
}

// BackupParts are the parts, in the order the Health page shows them.
var BackupParts = []BackupPart{
	{"history", "Watch history", "history"},
	{"ratings", "Ratings", "ratings"},
	{"watchlist", "Watchlist and lists", "watchlist and lists"},
	{"checkins", "Check-ins", "check-ins"},
	{"recs", "Recommendations and ignored", "recommendations"},
	{"playlists", "Plex playlists (smart ones too)", "Plex playlists"},
	{"plexarchive", "Plex library archive", "Plex library archive"},
	{"shelf", "Books, games and comics shelf", "shelf"},
	{"settings", "Settings and people", "settings and people"},
}

const (
	backupPartsKey   = "backup|parts" // JSON list of part keys; missing or empty means everything
	backupPartsTable = "backup_parts"
	partsMarker      = "-only-"
)

// partRows is the rows of one table that belong to a part. where uses %[1]s
// for the schema the rows are read from; "" means every row.
type partRows struct{ table, where string }

// keptKV are kv rows that belong to this server, not to its settings: they
// are never replaced by a restore.
var keptKV = append([]string{"backup|", "backup_check|", "vault|", "playlist_backup|"}, rebuildableKV...)

func kvSettingsWhere() string {
	var out []string
	for _, p := range keptKV {
		out = append(out, fmt.Sprintf("substr(k,1,%d)<>'%s'", len(p), strings.ReplaceAll(p, "'", "''")))
	}
	return strings.Join(out, " AND ")
}

// partTables lists each part's tables, parents before the rows that point at them.
var partTables = map[string][]partRows{
	"history":   {{"plays", ""}, {"removed_plays", ""}},
	"ratings":   {{"ratings", ""}},
	"checkins":  {{"checkins", ""}},
	"watchlist": {{"watch_lists", ""}, {"watch_items", ""}, {"dropped_shows", ""}},
	"recs":      {{"rec_runs", ""}, {"recs", ""}, {"rec_ignores", ""}},
	"playlists": {{"plex_lists", "kind='playlist'"},
		{"plex_list_items", "list_id IN (SELECT id FROM %[1]s.plex_lists WHERE kind='playlist')"},
		{"plex_versions", "kind='playlist'"}},
	"plexarchive": {{"plex_items", ""}, {"plex_lists", "kind<>'playlist'"},
		{"plex_list_items", "list_id IN (SELECT id FROM %[1]s.plex_lists WHERE kind<>'playlist')"},
		{"plex_versions", "kind<>'playlist'"}},
	"shelf": {{"shelf_items", ""}, {"shelf_events", ""}, {"comics", ""}, {"comic_reads", ""}},
	"settings": {{"settings", ""}, {"kv", kvSettingsWhere()}, {"tokens", ""}, {"auth_totp", ""}, {"auth_recovery", ""},
		{"auth_passkeys", ""}, {"auth_tokens", ""}, {"autodelete_rules", ""}},
}

// inSchema names the schema a part's condition reads other tables from.
func inSchema(where, schema string) string { return strings.ReplaceAll(where, "%[1]s", schema) }

// mediaUsers are the tables whose rows point at media; a backup holding any
// of them keeps the media they point at.
var mediaUsers = map[string]bool{"plays": true, "removed_plays": true, "ratings": true, "checkins": true}

// CleanParts keeps known part keys, in the standard order. All of them, or
// none, means everything: it returns nil.
func CleanParts(keys []string) []string {
	want := map[string]bool{}
	for _, k := range keys {
		want[strings.TrimSpace(k)] = true
	}
	var out []string
	for _, p := range BackupParts {
		if want[p.Key] {
			out = append(out, p.Key)
		}
	}
	if len(out) == len(BackupParts) {
		return nil
	}
	return out
}

// PartsText is "Everything", or the parts in plain words: "History, ratings".
func PartsText(keys []string) string {
	if len(keys) == 0 {
		return "Everything"
	}
	var names []string
	for _, p := range BackupParts {
		for _, k := range keys {
			if k == p.Key {
				names = append(names, p.short)
			}
		}
	}
	s := strings.Join(names, ", ")
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// BackupPartsChoice is what new backups hold: nil means everything.
func (s *Store) BackupPartsChoice(ctx context.Context) []string {
	v, _ := s.GetKV(ctx, backupPartsKey)
	var keys []string
	if v == "" || json.Unmarshal([]byte(v), &keys) != nil {
		return nil
	}
	return CleanParts(keys)
}

// SetBackupPartsChoice saves what new backups hold; nil (or every part)
// means everything.
func (s *Store) SetBackupPartsChoice(ctx context.Context, keys []string) error {
	keys = CleanParts(keys)
	if keys == nil {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM kv WHERE k=?`, backupPartsKey)
		return err
	}
	b, _ := json.Marshal(keys)
	return s.SetKV(ctx, backupPartsKey, string(b))
}

func partsSuffix(keys []string) string {
	if len(keys) == 0 {
		return ""
	}
	return partsMarker + strings.Join(keys, "-")
}

// partsFromName reads the parts from a backup's file name; nil is everything.
func partsFromName(name string) []string {
	base := filepath.Base(name)
	i := strings.Index(base, partsMarker)
	if i < 0 {
		return nil
	}
	rest := base[i+len(partsMarker):]
	if j := strings.IndexByte(rest, '.'); j >= 0 {
		rest = rest[:j]
	}
	keys := CleanParts(strings.Split(rest, "-"))
	if keys == nil {
		return nil
	}
	return keys
}

// Partial reports whether this backup holds only some parts.
func (b BackupFile) Partial() bool { return len(b.Parts) > 0 }

// PartsText says what this backup holds: "Everything" or "History, ratings".
func (b BackupFile) PartsText() string { return PartsText(b.Parts) }

// shapeSnapshot makes a fresh plain backup copy at path hold only the chosen
// parts (nil: everything), and records them in it.
func shapeSnapshot(ctx context.Context, path string, parts []string) error {
	dsn, err := sqliteDSN(path, nil, "vfs=os")
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// A database restored from a partial backup carries its table; a new
	// backup says only what it holds itself.
	if _, err := db.ExecContext(ctx, `DROP TABLE IF EXISTS `+backupPartsTable); err != nil {
		return err
	}
	if len(parts) == 0 {
		return nil
	}
	// Which rows of each table to keep: "" for all of them.
	keep := map[string][]string{}
	whole := map[string]bool{}
	for _, p := range parts {
		for _, t := range partTables[p] {
			if t.where == "" {
				whole[t.table] = true
			} else {
				keep[t.table] = append(keep[t.table], "("+inSchema(t.where, "main")+")")
			}
			if mediaUsers[t.table] {
				whole["media"] = true
			}
		}
	}
	tables, err := tableNames(ctx, db, "main")
	if err != nil {
		return err
	}
	var first, then []string // rows chosen by another table's rows go first
	for _, t := range tables {
		q := ""
		switch {
		case whole[t]:
			continue
		case len(keep[t]) > 0:
			q = `DELETE FROM "` + t + `" WHERE NOT (` + strings.Join(keep[t], " OR ") + `)`
		default:
			q = `DELETE FROM "` + t + `"`
		}
		if strings.Contains(q, "SELECT") {
			first = append(first, q)
		} else {
			then = append(then, q)
		}
	}
	for _, q := range append(first, then...) {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("couldn't leave out the parts not chosen: %w", err)
		}
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE `+backupPartsTable+` (part TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	for _, p := range parts {
		if _, err := db.ExecContext(ctx, `INSERT INTO `+backupPartsTable+` VALUES(?)`, p); err != nil {
			return err
		}
	}
	_, err = db.ExecContext(ctx, `VACUUM`)
	return err
}

func tableNames(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, schema string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM `+schema+`.sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ---------- restoring the parts a backup holds ----------

// RestoredParts says what a parts restore put back.
type RestoredParts struct {
	Parts []string
	Rows  int64
}

// RestoreParts puts back the parts a backup holds (all of them for a full
// backup), replacing only those parts, in one transaction. The backup is
// opened and checked first, as the Health page's test does, and each
// table's restored rows must match the backup's count or nothing changes.
func (s *Store) RestoreParts(ctx context.Context, path string, report func(string)) (RestoredParts, error) {
	defer s.forgetCounts()
	defer s.forgetUsers(ctx)
	var res RestoredParts
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	if filepath.Dir(path) != filepath.Join(s.dir, "backups") {
		return res, errors.New("that isn't one of this server's backups")
	}
	report("checking the backup")
	if c := s.VerifyBackup(ctx, path); !c.OK {
		return res, fmt.Errorf("the backup failed its check, so nothing was restored: %s", c.Problem)
	}
	work, err := workDir(filepath.Dir(path))
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(work)
	plain, key, err := s.openBackupCopy(ctx, path, work)
	if err != nil {
		return res, err
	}
	defer wipeFile(filepath.Join(work, archiveDB))
	// An ordinary file says so, or it would inherit this connection's
	// encrypting layer.
	params := "mode=ro"
	if key == nil {
		params += "&vfs=os"
	}
	dsn, err := sqliteDSN(plain, key, params)
	if err != nil {
		return res, err
	}

	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return res, err
	}
	bad := false
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `DROP TABLE IF EXISTS temp.bt_media_map`)
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `DROP TABLE IF EXISTS temp.bt_media_new`)
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), `DETACH DATABASE bk`); err != nil && !strings.Contains(err.Error(), "no such database") {
			bad = true
		}
		if bad { // never hand the pool a connection still holding the backup
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS bk`, dsn); err != nil {
		return res, fmt.Errorf("couldn't open the backup: %w", err)
	}
	have, err := tableNames(ctx, conn, "bk")
	if err != nil {
		return res, err
	}
	inBackup := map[string]bool{}
	for _, t := range have {
		inBackup[t] = true
	}
	res.Parts = nil
	if inBackup[backupPartsTable] {
		rows, err := conn.QueryContext(ctx, `SELECT part FROM bk.`+backupPartsTable)
		if err != nil {
			return res, err
		}
		var keys []string
		for rows.Next() {
			var k string
			if rows.Scan(&k) == nil {
				keys = append(keys, k)
			}
		}
		rows.Close()
		res.Parts = CleanParts(keys)
	}
	parts := res.Parts
	if parts == nil {
		for _, p := range BackupParts {
			parts = append(parts, p.Key)
		}
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	needMedia := []string{}
	for _, p := range parts {
		for _, t := range partTables[p] {
			if mediaUsers[t.table] && inBackup[t.table] {
				needMedia = append(needMedia, `SELECT media_id FROM bk."`+t.table+`"`)
			}
		}
	}
	if len(needMedia) > 0 {
		report("matching titles")
		if err := mapMedia(ctx, tx, strings.Join(needMedia, " UNION ")); err != nil {
			return res, err
		}
	}
	for _, p := range parts {
		report("putting back " + PartsText([]string{p}))
		tables := partTables[p]
		// Out first, children before parents; then in, parents first.
		for i := len(tables) - 1; i >= 0; i-- {
			t := tables[i]
			if !inBackup[t.table] {
				continue // an older backup without this table: leave it alone
			}
			q := `DELETE FROM main."` + t.table + `"`
			if t.where != "" {
				q += ` WHERE ` + inSchema(t.where, "main")
			}
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return res, fmt.Errorf("%s: %w", t.table, err)
			}
		}
		for _, t := range tables {
			if !inBackup[t.table] {
				continue
			}
			n, err := copyRows(ctx, tx, t, len(needMedia) > 0 && mediaUsers[t.table])
			if err != nil {
				return res, err
			}
			res.Rows += n
		}
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	s.gen.Add(1)
	return res, nil
}

// mapMedia fills temp.bt_media_map: for each title the backup's rows point
// at, the same title here. A title the database no longer has is added.
func mapMedia(ctx context.Context, tx *sql.Tx, needed string) error {
	steps := []string{
		`CREATE TEMP TABLE bt_media_map(old INTEGER PRIMARY KEY, new INTEGER NOT NULL)`,
		`INSERT INTO temp.bt_media_map SELECT b.id, m.id FROM bk.media b JOIN main.media m ON m.id=b.id AND m.kind=b.kind
			AND m.title=b.title AND m.show_title IS b.show_title AND m.album IS b.album AND m.season IS b.season AND m.episode IS b.episode
			WHERE b.id IN (` + needed + `)`,
		`INSERT OR IGNORE INTO temp.bt_media_map SELECT b.id, m.id FROM bk.media b JOIN main.media m ON m.plex_guid=b.plex_guid
			WHERE b.plex_guid IS NOT NULL AND b.id IN (` + needed + `)`,
		`CREATE TEMP TABLE bt_media_new AS SELECT id AS old, (SELECT COALESCE(MAX(id),0) FROM main.media) + ROW_NUMBER() OVER (ORDER BY id) AS new
			FROM bk.media WHERE id IN (` + needed + `) AND id NOT IN (SELECT old FROM temp.bt_media_map)`,
	}
	for _, q := range steps {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("matching titles: %w", err)
		}
	}
	cols, err := commonColumns(ctx, tx, "media")
	if err != nil {
		return err
	}
	var plainCols, fromB []string
	for _, c := range cols {
		if c != "id" {
			plainCols = append(plainCols, `"`+c+`"`)
			fromB = append(fromB, `b."`+c+`"`)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO main.media(id,`+strings.Join(plainCols, ",")+`) SELECT n.new,`+strings.Join(fromB, ",")+
		` FROM bk.media b JOIN temp.bt_media_new n ON n.old=b.id`); err != nil {
		return fmt.Errorf("adding titles: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO temp.bt_media_map SELECT old, new FROM temp.bt_media_new`)
	return err
}

// commonColumns are the columns a table has both here and in the backup, so
// a backup from an older version still restores.
func commonColumns(ctx context.Context, tx *sql.Tx, table string) ([]string, error) {
	cols := func(schema string) ([]string, error) {
		rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?, ?)`, table, schema)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		return out, rows.Err()
	}
	here, err := cols("main")
	if err != nil {
		return nil, err
	}
	there, err := cols("bk")
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, c := range there {
		in[c] = true
	}
	var out []string
	for _, c := range here {
		if in[c] {
			out = append(out, c)
		}
	}
	return out, nil
}

// copyRows copies one part's rows of a table from the backup, and checks
// that every one arrived.
func copyRows(ctx context.Context, tx *sql.Tx, t partRows, remap bool) (int64, error) {
	cols, err := commonColumns(ctx, tx, t.table)
	if err != nil {
		return 0, err
	}
	var names, exprs []string
	for _, c := range cols {
		names = append(names, `"`+c+`"`)
		if remap && c == "media_id" {
			exprs = append(exprs, `COALESCE((SELECT new FROM temp.bt_media_map WHERE old=src.media_id), src.media_id)`)
		} else {
			exprs = append(exprs, `src."`+c+`"`)
		}
	}
	where := ""
	if t.where != "" {
		where = ` WHERE ` + inSchema(t.where, "bk")
	}
	var want int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM bk."`+t.table+`"`+where).Scan(&want); err != nil {
		return 0, err
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO main."`+t.table+`"(`+strings.Join(names, ",")+`) SELECT `+strings.Join(exprs, ",")+
		` FROM bk."`+t.table+`" AS src`+where)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", t.table, err)
	}
	got, _ := r.RowsAffected()
	if got != want {
		return 0, fmt.Errorf("%s: %d rows restored, but the backup has %d; nothing was changed", t.table, got, want)
	}
	return got, nil
}

// openBackupCopy decrypts a backup into work and returns the database to
// read, with the key it needs (nil for an ordinary file).
func (s *Store) openBackupCopy(ctx context.Context, path, work string) (string, []byte, error) {
	p := filepath.Join(work, archiveDB)
	switch backupFormat(path) {
	case "standard":
		pw := s.archivePassword(ctx)
		if pw == "" {
			return "", nil, errors.New("the recovery key isn't saved here, so this backup can't be opened")
		}
		r, err := sevenzip.Open(path)
		if err != nil {
			return "", nil, err
		}
		defer r.Close()
		return p, nil, extractTo(r, archiveDB, pw, p)
	case "encrypted":
		if s.enc == nil {
			return "", nil, errors.New("encryption is off, so this backup can't be opened")
		}
		plain, err := vault.OpenFile(path, p, s.enc.Key)
		if err != nil {
			return "", nil, err
		}
		if plain {
			return p, nil, nil
		}
		return p, s.enc.Key, nil
	}
	switch {
	case strings.HasSuffix(path, ".gz"):
		return p, nil, gunzipFile(path, p)
	case strings.HasSuffix(path, ".zst"):
		return p, nil, unzstdFile(path, p)
	}
	return path, nil, nil
}

// ---------- private files beside the backups ----------

// BackupsDir is the folder backups are kept in.
func (s *Store) BackupsDir() string { return filepath.Join(s.dir, "backups") }

// FreeSpace is what is left on the data folder's disk, -1 when the system won't say.
func (s *Store) FreeSpace() int64 { return diskFree(s.dir) }

// SealedExt ends the name of a private file when encryption is on.
const SealedExt = ".btseal"

// PrivateExt is the extension WritePrivateFile adds: SealedExt when the
// database is encrypted, so files beside it are too.
func (s *Store) PrivateExt() string {
	if s.enc != nil {
		return SealedExt
	}
	return ""
}

// WritePrivateFile writes what gen produces to dst, encrypted with the data
// key when encryption is on (dst should then end in SealedExt). It appears
// whole or not at all.
func (s *Store) WritePrivateFile(dst string, gen func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".partial"
	os.Remove(tmp)
	write := func(p string) error {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		err = gen(f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	}
	if s.enc == nil {
		if err := write(tmp); err != nil {
			os.Remove(tmp)
			return err
		}
	} else {
		work, err := workDir(filepath.Dir(dst))
		if err != nil {
			return err
		}
		defer os.RemoveAll(work)
		plain := filepath.Join(work, "file")
		defer wipeFile(plain)
		if err := write(plain); err != nil {
			return err
		}
		if err := vault.SealFile(plain, tmp, s.enc.Vault, s.enc.Key); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// ReadPrivateFile hands use the contents of a file WritePrivateFile wrote.
func (s *Store) ReadPrivateFile(src string, use func(io.Reader) error) error {
	if !strings.HasSuffix(src, SealedExt) {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		return use(f)
	}
	if s.enc == nil {
		return errors.New("this file is encrypted, and encryption is off here")
	}
	work, err := workDir(filepath.Dir(src))
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	plain := filepath.Join(work, "file")
	defer wipeFile(plain)
	if _, err := vault.OpenFile(src, plain, s.enc.Key); err != nil {
		return err
	}
	f, err := os.Open(plain)
	if err != nil {
		return err
	}
	defer f.Close()
	return use(f)
}
