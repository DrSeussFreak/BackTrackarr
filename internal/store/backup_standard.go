package store

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sevenzip"
	"github.com/DrSeussFreak/BackTrackarr/internal/vault"
)

// A standard backup is a 7z archive protected with AES-256. 7-Zip, Keka and
// PeaZip open it with the recovery key as the password, with no need for
// BackTrackarr. Inside: an ordinary SQLite database, the main tables again as
// CSV and JSON, and a README. The older .btbak format can still be restored.

const (
	archivePasswordKey = "backup|archive_password"
	backupCheckPrefix  = "backup_check|"
	archiveDB          = "backtrackarr.db"
	archiveKeys        = "backtrackarr-key.json"
	archiveManifest    = "manifest.json"
	archiveReadme      = "README.txt"
)

const archiveReadmeText = `BackTrackarr backup
===================

This is a standard 7z archive. Everything except this file and
backtrackarr-key.json is encrypted with AES-256.

To open it, use 7-Zip (Windows), Keka (Mac), PeaZip or p7zip (Linux). The
password is your BackTrackarr recovery key, typed in capitals with the dashes,
exactly as it was shown when you turned encryption on.

What's inside

  backtrackarr.db   The whole database, in SQLite format. Open it with
                    DB Browser for SQLite, DBeaver or the sqlite3 command.
  csv/              The main tables as spreadsheets (Excel, Numbers, Sheets).
  json/             The same tables as JSON, for scripts.
  manifest.json     When this backup was made and how many rows each table has.
  backtrackarr-key.json
                    Lets BackTrackarr restore this backup with your key file.
                    It holds no usable key by itself.

  history           Everything watched or listened to, one row per play.
  ratings           Your ratings.
  lists             Plex playlists and collections, one row per item.
  comics            Your comics, and comic_reads for when each was read.
  books             Books and audiobooks.
  games             Games.
  reading_and_play_log
                    Each reading, listening or gaming session.

Times are in UTC. The database holds more than the CSV files do, including
settings and saved keys for other services, so keep it private.

To restore into BackTrackarr, see docs/INSTALL.md in the project, or run:
  backtrackarr restore /path/to/this-file.7z
`

type archiveKeyFile struct {
	Vault    vault.Vault `json:"vault"`
	Password vault.Wrap  `json:"password"`
}

type backupManifest struct {
	Format  int              `json:"format"`
	Created string           `json:"created"`
	App     string           `json:"app"`
	Tables  map[string]int64 `json:"tables"`
	Parts   []string         `json:"parts,omitempty"` // only these parts; none means everything
}

type backupExport struct{ name, query string }

const isoTime = `strftime('%Y-%m-%dT%H:%M:%SZ', `

var backupExports = []backupExport{
	{"history", `SELECT ` + isoTime + `p.watched_at, 'unixepoch') AS watched_at, p.user, m.kind, m.title, m.show_title, m.season, m.episode,
		m.year, m.album, p.source, p.player, p.private, m.imdb, m.tmdb, m.tvdb, m.show_imdb, m.show_tmdb, m.show_tvdb
		FROM plays p JOIN media m ON m.id=p.media_id ORDER BY p.watched_at, p.id`},
	{"ratings", `SELECT r.user, r.rating, ` + isoTime + `r.rated_at, 'unixepoch') AS rated_at, m.kind, m.title, m.show_title, m.season, m.episode,
		m.year, m.imdb, m.tmdb, m.tvdb FROM ratings r JOIN media m ON m.id=r.media_id ORDER BY r.rated_at`},
	{"lists", `SELECT l.title AS list, l.kind, l.owner, i.position, i.title, i.type, i.guid
		FROM plex_lists l JOIN plex_list_items i ON i.list_id=l.id WHERE l.deleted_at IS NULL ORDER BY l.kind, l.title, i.position`},
	{"comics", `SELECT series, issue, variant, title, publisher, release_date, cover_date, barcode, format, is_read, rating FROM comics ORDER BY series, issue`},
	{"comic_reads", `SELECT c.series, c.issue, c.title, ` + isoTime + `r.read_at, 'unixepoch') AS read_at, r.source
		FROM comic_reads r JOIN comics c ON c.id=r.comic_id ORDER BY r.read_at`},
	{"books", `SELECT media_type, title, creator, series, isbn, asin, year, pages, duration_s, status, rating, progress,
		CASE WHEN COALESCE(last_activity,0)>0 THEN ` + isoTime + `last_activity, 'unixepoch') END AS last_activity, source
		FROM shelf_items WHERE media_type IN ('book','audiobook') ORDER BY title`},
	{"games", `SELECT title, platform, year, status, rating, playtime_s,
		CASE WHEN COALESCE(last_activity,0)>0 THEN ` + isoTime + `last_activity, 'unixepoch') END AS last_activity, source
		FROM shelf_items WHERE media_type='game' ORDER BY title`},
	{"reading_and_play_log", `SELECT CASE WHEN e.at>0 THEN ` + isoTime + `e.at, 'unixepoch') END AS at, e.user, i.media_type, i.title, e.kind,
		e.duration_s, e.progress, e.device, e.source FROM shelf_events e JOIN shelf_items i ON i.id=e.item_id ORDER BY e.at, e.id`},
}

func (s *Store) archivePassword(ctx context.Context) string {
	if s.enc == nil {
		return ""
	}
	v, _ := s.GetKV(ctx, archivePasswordKey)
	return v
}

// StandardBackups reports whether backups are written in the standard format.
func (s *Store) StandardBackups(ctx context.Context) bool { return s.archivePassword(ctx) != "" }

// EnableStandardBackups checks the recovery key and keeps it, inside the
// encrypted database, as the password for standard backups.
func (s *Store) EnableStandardBackups(ctx context.Context, recovery string) error {
	if s.enc == nil {
		return errors.New("turn on encryption first")
	}
	if _, err := s.enc.Vault.OpenWithRecovery(recovery); err != nil {
		return errors.New("that isn't this server's recovery key")
	}
	return s.SetKV(ctx, archivePasswordKey, vault.FormatRecovery(recovery))
}

// DisableStandardBackups goes back to the .btbak format and forgets the
// saved recovery key.
func (s *Store) DisableStandardBackups(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM kv WHERE k=?`, archivePasswordKey)
	return err
}

// wipeFile overwrites a temporary plain copy before deleting it.
func wipeFile(path string) {
	if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		if info, err := f.Stat(); err == nil {
			zero := make([]byte, 1<<20)
			for left := info.Size(); left > 0; left -= int64(len(zero)) {
				if _, err := f.Write(zero[:min(int64(len(zero)), left)]); err != nil {
					break
				}
			}
			f.Sync()
		}
		f.Close()
	}
	removeDBFiles(path)
}

// workDir is a private folder for a plain copy, off the data volume when the
// system allows it.
func workDir(fallback string) (string, error) {
	if d, err := os.MkdirTemp("", "backtrackarr-*"); err == nil {
		return d, nil
	}
	return os.MkdirTemp(fallback, ".work-*")
}

// encryptInto writes the ordinary database at plain to dst, encrypted with
// key, for a restore.
func encryptInto(ctx context.Context, plain, dst string, key []byte) error {
	removeDBFiles(dst)
	src, err := openPlain(plain)
	if err != nil {
		return err
	}
	target, err := sqliteDSN(dst, key, "")
	if err != nil {
		src.Close()
		return err
	}
	_, err = src.ExecContext(ctx, `VACUUM INTO ?`, target)
	src.Close()
	if err != nil {
		removeDBFiles(dst)
		return errors.New("couldn't write the restored database; check free disk space")
	}
	_ = os.Chmod(dst, 0o600)
	return nil
}

func openPlain(path string) (*sql.DB, error) {
	dsn, err := sqliteDSN(path, nil, "mode=ro")
	if err != nil {
		return nil, err
	}
	return sql.Open("sqlite3", dsn)
}

func tableCounts(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	out := map[string]int64{}
	for _, n := range names {
		var c int64
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+strings.ReplaceAll(n, `"`, `""`)+`"`).Scan(&c); err != nil {
			return nil, err
		}
		out[n] = c
	}
	return out, rows.Err()
}

// exportRows runs a query and hands each row over as plain values.
func exportRows(ctx context.Context, db *sql.DB, query string, head func([]string) error, row func([]any) error) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	if err := head(cols); err != nil {
		return err
	}
	vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range vals {
			switch x := v.(type) {
			case []byte:
				vals[i] = string(x)
			case time.Time: // the driver turns date text into a time
				vals[i] = x.UTC().Format(time.RFC3339)
			}
		}
		if err := row(vals); err != nil {
			return err
		}
	}
	return rows.Err()
}

func exportCSV(ctx context.Context, db *sql.DB, query string, w io.Writer) error {
	cw := csv.NewWriter(w)
	rec := []string{}
	err := exportRows(ctx, db, query, func(cols []string) error { return cw.Write(cols) }, func(vals []any) error {
		rec = rec[:0]
		for _, v := range vals {
			if v == nil {
				rec = append(rec, "")
			} else {
				rec = append(rec, fmt.Sprint(v))
			}
		}
		return cw.Write(rec)
	})
	if err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func exportJSON(ctx context.Context, db *sql.DB, query string, w io.Writer) error {
	var cols []string
	first := true
	if _, err := io.WriteString(w, "["); err != nil {
		return err
	}
	err := exportRows(ctx, db, query, func(c []string) error { cols = c; return nil }, func(vals []any) error {
		sep := ",\n"
		if first {
			sep, first = "\n", false
		}
		if _, err := io.WriteString(w, sep); err != nil {
			return err
		}
		// Keys in column order, so every row reads the same way.
		if _, err := io.WriteString(w, "{"); err != nil {
			return err
		}
		for i, v := range vals {
			k, _ := json.Marshal(cols[i])
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if i > 0 {
				io.WriteString(w, ",")
			}
			w.Write(k)
			io.WriteString(w, ":")
			if _, err := w.Write(b); err != nil {
				return err
			}
		}
		_, err := io.WriteString(w, "}")
		return err
	})
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, "\n]\n")
	return err
}

// addStream writes a generated file into the archive without holding it in memory.
func addStream(w *sevenzip.Writer, name string, mod time.Time, gen func(io.Writer) error) error {
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(gen(pw)) }()
	err := w.Add(name, mod, pr, true)
	pr.CloseWithError(err) // unblock the generator if the archive stopped first
	return err
}

// backupStandard writes one standard backup and checks it before it counts.
func (s *Store) backupStandard(ctx context.Context, name, password string, parts []string) (string, error) {
	work, err := workDir(filepath.Dir(name))
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	plain := filepath.Join(work, archiveDB)
	defer wipeFile(plain)
	// "vfs=os" writes an ordinary file; without it the copy would inherit this
	// connection's encrypting layer.
	target, err := sqliteDSN(plain, nil, "vfs=os")
	if err != nil {
		return "", err
	}
	if _, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, target); err != nil {
		return "", errors.New("couldn't write the backup; check free disk space")
	}
	if err := trimRebuildable(ctx, plain); err != nil {
		return "", err
	}
	if err := shapeSnapshot(ctx, plain, parts); err != nil {
		return "", err
	}
	if err := checkSnapshotKey(ctx, plain, nil); err != nil {
		return "", damagedCopy{fmt.Errorf("backup failed its integrity check: %w", err)}
	}
	db, err := openPlain(plain)
	if err != nil {
		return "", err
	}
	defer db.Close()
	now := time.Now()
	man := backupManifest{Format: 1, Created: now.UTC().Format(time.RFC3339), App: model.Version, Parts: parts}
	if man.Tables, err = tableCounts(ctx, db); err != nil {
		return "", err
	}
	note, err := vault.SealNote(s.enc.Key, []byte(password))
	if err != nil {
		return "", err
	}
	keys, _ := json.MarshalIndent(archiveKeyFile{Vault: *s.enc.Vault, Password: note}, "", "  ")
	manifest, _ := json.MarshalIndent(man, "", "  ")

	part := name + ".partial"
	os.Remove(part)
	w, err := sevenzip.Create(part, password)
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(part)
		}
	}()
	add := func() error {
		readme := archiveReadmeText
		if len(parts) > 0 {
			readme = "THIS BACKUP HOLDS ONLY SOME PARTS: " + PartsText(parts) + ".\nThe other tables are empty.\n\n" + readme
		}
		if err := w.Add(archiveReadme, now, strings.NewReader(readme), false); err != nil {
			return err
		}
		if err := w.Add(archiveKeys, now, strings.NewReader(string(keys)), false); err != nil {
			return err
		}
		if err := w.Add(archiveManifest, now, strings.NewReader(string(manifest)), true); err != nil {
			return err
		}
		f, err := os.Open(plain)
		if err != nil {
			return err
		}
		err = w.Add(archiveDB, now, f, true)
		f.Close()
		if err != nil {
			return err
		}
		for _, ex := range backupExports {
			if err := addStream(w, "csv/"+ex.name+".csv", now, func(out io.Writer) error { return exportCSV(ctx, db, ex.query, out) }); err != nil {
				return err
			}
			if err := addStream(w, "json/"+ex.name+".json", now, func(out io.Writer) error { return exportJSON(ctx, db, ex.query, out) }); err != nil {
				return err
			}
		}
		return nil
	}
	err = add()
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("couldn't write the backup: %w", err)
	}
	if _, err := checkArchive(ctx, part, password); err != nil {
		return "", damagedCopy{fmt.Errorf("the new backup failed its check, so it was not kept: %w", err)}
	}
	if err := os.Rename(part, name); err != nil {
		return "", err
	}
	ok = true
	return name, nil
}

// checkArchive opens a standard backup the way a restore would: every file
// is decrypted and checked, the database passes SQLite's own check, and its
// row counts match what was recorded when it was made. It returns the rows.
func checkArchive(ctx context.Context, path, password string) (int64, error) {
	r, err := sevenzip.Open(path)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	var manifest strings.Builder
	hasDB := false
	for _, f := range r.Files {
		switch f.Name {
		case archiveDB:
			hasDB = true // checked below, while it is written out
		case archiveManifest:
			if err := r.Extract(f.Name, password, &manifest); err != nil {
				return 0, err
			}
		default:
			if err := r.Extract(f.Name, password, io.Discard); err != nil {
				return 0, fmt.Errorf("%s: %w", f.Name, err)
			}
		}
	}
	var man backupManifest
	if !hasDB || json.Unmarshal([]byte(manifest.String()), &man) != nil || man.Tables == nil {
		return 0, errors.New("the backup is missing its database or its manifest")
	}
	work, err := workDir(filepath.Dir(path))
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(work)
	plain := filepath.Join(work, archiveDB)
	defer wipeFile(plain)
	if err := extractTo(r, archiveDB, password, plain); err != nil {
		return 0, err
	}
	if err := fullCheck(ctx, plain, nil); err != nil {
		return 0, fmt.Errorf("the database inside failed its check: %w", err)
	}
	db, err := openPlain(plain)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	got, err := tableCounts(ctx, db)
	if err != nil {
		return 0, err
	}
	var total int64
	for t, want := range man.Tables {
		if got[t] != want {
			return 0, fmt.Errorf("table %s has %d rows, but %d were backed up", t, got[t], want)
		}
		total += want
	}
	if len(got) != len(man.Tables) {
		return 0, errors.New("the database inside has different tables than were backed up")
	}
	return total, nil
}

func extractTo(r *sevenzip.Reader, name, password, dst string) error {
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = r.Extract(name, password, out)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// fullCheck is SQLite's thorough check, plus broken links between tables.
func fullCheck(ctx context.Context, path string, key []byte) error {
	dsn, err := sqliteDSN(path, key, "mode=ro")
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return errors.New("couldn't open the database")
	}
	defer db.Close()
	return checkDB(ctx, db, true)
}

// checkDB runs SQLite's integrity check (the quick one unless thorough) and
// the foreign-key check.
func checkDB(ctx context.Context, db *sql.DB, thorough bool) error {
	q := `PRAGMA quick_check(1)`
	if thorough {
		q = `PRAGMA integrity_check(1)`
	}
	var res string
	if err := db.QueryRowContext(ctx, q).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return errors.New(res)
	}
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table string
		var rest [3]any
		_ = rows.Scan(&table, &rest[0], &rest[1], &rest[2])
		return fmt.Errorf("table %s points at a row that no longer exists", table)
	}
	return rows.Err()
}

// ---------- the list of backups, and what their checks found ----------

// BackupCheck is the result of opening a backup and checking it.
type BackupCheck struct {
	At      int64  `json:"at"`
	OK      bool   `json:"ok"`
	Problem string `json:"problem,omitempty"`
	Rows    int64  `json:"rows,omitempty"`
	First   string `json:"first,omitempty"` // it failed the first time for this, then passed
}

// BackupFile is one backup on this server.
type BackupFile struct {
	Name   string
	Path   string
	Size   int64
	Made   int64
	Format string // standard | encrypted | plain
	Check  *BackupCheck
	Parts  []string // only these parts (see BackupParts); nil means everything
}

func backupFormat(name string) string {
	switch {
	case strings.HasSuffix(name, ".7z"):
		return "standard"
	case strings.HasSuffix(name, ".btbak"):
		return "encrypted"
	}
	return "plain"
}

func (s *Store) backupPaths() []string {
	var out []string
	for _, g := range []string{"backtrackarr-*.db", "backtrackarr-*.db.gz", "backtrackarr-*.db.zst", "backtrackarr-*.btbak", "backtrackarr-*.7z"} {
		m, _ := filepath.Glob(filepath.Join(s.dir, "backups", g))
		out = append(out, m...)
	}
	// Names start with the date, so this is oldest first whatever the format.
	sort.Slice(out, func(a, b int) bool { return filepath.Base(out[a]) < filepath.Base(out[b]) })
	return out
}

// Backups lists the backups here, newest first, with each one's last check.
func (s *Store) Backups(ctx context.Context) []BackupFile {
	var out []BackupFile
	for _, p := range s.backupPaths() {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		b := BackupFile{Name: filepath.Base(p), Path: p, Size: info.Size(), Made: info.ModTime().Unix(), Format: backupFormat(p), Parts: partsFromName(p)}
		if v, _ := s.GetKV(ctx, backupCheckPrefix+b.Name); v != "" {
			var c BackupCheck
			if json.Unmarshal([]byte(v), &c) == nil {
				b.Check = &c
			}
		}
		out = append([]BackupFile{b}, out...)
	}
	return out
}

// VerifyBackup opens one backup as a restore would, checks it, and records
// what it found.
func (s *Store) VerifyBackup(ctx context.Context, path string) BackupCheck {
	c := BackupCheck{At: time.Now().Unix()}
	rows, err := s.verifyAny(ctx, path)
	if err != nil && ctx.Err() == nil {
		// Read again before it is blamed: the reading can be at fault.
		first := err.Error()
		if rows, err = s.verifyAny(ctx, path); err == nil {
			c.First = first
			s.NoteBackupDamage(ctx, first)
		}
	}
	if err != nil {
		c.Problem = err.Error()
	} else {
		c.OK, c.Rows = true, rows
	}
	if err != nil && ctx.Err() != nil {
		return c // cut off, which says nothing about the backup
	}
	if b, err := json.Marshal(c); err == nil {
		_ = s.SetKV(context.WithoutCancel(ctx), backupCheckPrefix+filepath.Base(path), string(b))
	}
	return c
}

func (s *Store) verifyAny(ctx context.Context, path string) (int64, error) {
	if err := s.hooked("test", func() error { return nil }); err != nil {
		return 0, err
	}
	switch backupFormat(path) {
	case "standard":
		pw := s.archivePassword(ctx)
		if pw == "" {
			return 0, errors.New("the recovery key isn't saved here, so this backup can't be opened to check it")
		}
		rows, err := checkArchive(ctx, path, pw)
		if errors.Is(err, sevenzip.ErrPassword) {
			err = errors.New("the archive is damaged, or was made with a different recovery key")
		}
		return rows, err
	case "encrypted":
		if s.enc == nil {
			return 0, errors.New("encryption is off, so this backup can't be opened to check it")
		}
		work, err := workDir(filepath.Dir(path))
		if err != nil {
			return 0, err
		}
		defer os.RemoveAll(work)
		p := filepath.Join(work, archiveDB)
		defer wipeFile(p)
		plain, err := vault.OpenFile(path, p, s.enc.Key)
		if err != nil {
			return 0, err
		}
		key := s.enc.Key
		if plain {
			key = nil
		}
		return countAfterCheck(ctx, p, key)
	}
	work, err := workDir(filepath.Dir(path))
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(work)
	p := path
	switch {
	case strings.HasSuffix(path, ".gz"):
		p = filepath.Join(work, archiveDB)
		if err := gunzipFile(path, p); err != nil {
			return 0, errors.New("the file is incomplete or damaged")
		}
	case strings.HasSuffix(path, ".zst"):
		p = filepath.Join(work, archiveDB)
		if err := unzstdFile(path, p); err != nil {
			return 0, errors.New("the file is incomplete or damaged")
		}
	}
	return countAfterCheck(ctx, p, nil)
}

func countAfterCheck(ctx context.Context, path string, key []byte) (int64, error) {
	if err := fullCheck(ctx, path, key); err != nil {
		return 0, fmt.Errorf("the database inside failed its check: %w", err)
	}
	dsn, err := sqliteDSN(path, key, "mode=ro")
	if err != nil {
		return 0, err
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	counts, err := tableCounts(ctx, db)
	var total int64
	for _, n := range counts {
		total += n
	}
	return total, err
}

func gunzipFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	zr, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, zr)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// forgetOldChecks drops check results for backups that are gone.
func (s *Store) forgetOldChecks(ctx context.Context) {
	have := map[string]bool{}
	for _, p := range s.backupPaths() {
		have[backupCheckPrefix+filepath.Base(p)] = true
	}
	keys, err := s.strings(ctx, `SELECT k FROM kv WHERE k LIKE ?`, backupCheckPrefix+"%")
	if err != nil {
		return
	}
	for _, k := range keys {
		if !have[k] {
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM kv WHERE k=?`, k)
		}
	}
}

// ---------- restoring a standard backup ----------

// restoreArchive puts a standard backup in place as an encrypted database.
func restoreArchive(ctx context.Context, dir, file string, keyFile []byte, recovery string) error {
	r, err := sevenzip.Open(file)
	if err != nil {
		return err
	}
	defer r.Close()
	var raw strings.Builder
	if err := r.Extract(archiveKeys, "", &raw); err != nil {
		return errors.New("this backup has no key information, so BackTrackarr can't restore it; open it with 7-Zip instead")
	}
	var kf archiveKeyFile
	if err := json.Unmarshal([]byte(raw.String()), &kf); err != nil {
		return errors.New("this backup's key information is damaged")
	}
	v := &kf.Vault
	data, err := v.OpenWithKeyFile(keyFile)
	if err != nil {
		if recovery == "" {
			return errors.New("the key file doesn't open this backup; also set RECOVERY_KEY")
		}
		if data, err = v.OpenWithRecovery(recovery); err != nil {
			return errors.New("neither the key file nor the recovery key opens this backup")
		}
		if err := v.Rewrap(data, keyFile); err != nil {
			return err
		}
	}
	password := vault.FormatRecovery(recovery)
	if pw, err := vault.OpenNote(data, kf.Password); err == nil {
		password = string(pw)
	}
	work, err := workDir(dir)
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	plain := filepath.Join(work, archiveDB)
	defer wipeFile(plain)
	if err := extractTo(r, archiveDB, password, plain); err != nil {
		return err
	}
	if err := fullCheck(ctx, plain, nil); err != nil {
		return fmt.Errorf("the database in this backup failed its check: %w", err)
	}
	path := filepath.Join(dir, dbFileName)
	tmp := path + ".restoring"
	if err := encryptInto(ctx, plain, tmp, data); err != nil {
		return err
	}
	if err := checkSnapshotKey(ctx, tmp, data); err != nil {
		removeDBFiles(tmp)
		return fmt.Errorf("the restored database failed its check: %w", err)
	}
	if err := v.Save(dir); err != nil {
		removeDBFiles(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		removeDBFiles(tmp)
		return err
	}
	return nil
}
