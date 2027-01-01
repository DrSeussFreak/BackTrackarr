package store

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/vault"
	"github.com/klauspost/compress/zstd"
)

// rebuildableKV are saved answers from other services (TMDB, OMDb, Comic
// Vine, Google Books, AI model lists). Each is fetched again when it is
// missing, so backups leave them out to stay small.
var rebuildableKV = []string{usersKey,
	"info2|",     // TMDB title details
	"details2|",  // recommendation details
	"providers|", // where a title streams
	"omdb|",      // OMDb ratings
	"cv|",        // Comic Vine
	"gb|",        // Google Books
	"tvlist|",    // a show's full episode list
	"ai_models|", // the AI providers' model lists

	"playlist_backup|list|", // what each kept playlists backup holds, read from its file again
}

// trimRebuildable drops the rebuildable caches from the ordinary database
// at path, a fresh backup copy, and compacts it.
func trimRebuildable(ctx context.Context, path string) error {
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
	var where []string
	var args []any
	for _, p := range rebuildableKV {
		where = append(where, "substr(k,1,?)=?")
		args = append(args, len(p), p)
	}
	res, err := db.ExecContext(ctx, `DELETE FROM kv WHERE `+strings.Join(where, " OR "), args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	_, err = db.ExecContext(ctx, `VACUUM`)
	return err
}

// zstdFile compresses src into dst with zstd (see vault.ZstdOptions). It is
// written to a temporary name first, so a crash never leaves half a backup.
func zstdFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".partial"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		out.Close()
		os.Remove(tmp)
		return err
	}
	zw, err := zstd.NewWriter(out, vault.ZstdOptions()...)
	if err != nil {
		return fail(err)
	}
	if _, err := io.Copy(zw, bufio.NewReaderSize(in, 256<<10)); err != nil {
		zw.Close()
		return fail(err)
	}
	if err := zw.Close(); err != nil {
		return fail(err)
	}
	if err := out.Sync(); err != nil {
		return fail(err)
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// unzstdFile expands a zstd file made by zstdFile.
func unzstdFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	zr, err := zstd.NewReader(bufio.NewReaderSize(in, 256<<10), zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(1<<30))
	if err != nil {
		return err
	}
	defer zr.Close()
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

// Recompressed is what RecompressBackup did to one file.
type Recompressed struct {
	Name          string
	Before, After int64
}

// OldUncompressedBackups lists backups made before compression: .btbak files
// holding the page-encrypted database, and plain .db or .db.gz copies.
func (s *Store) OldUncompressedBackups() []string {
	var out []string
	for _, p := range s.backupPaths() {
		switch {
		case strings.HasSuffix(p, ".btbak"):
			if s.enc == nil {
				continue
			}
			if isPlain, err := vault.BackupIsPlain(p); err == nil && !isPlain {
				out = append(out, p)
			}
		case strings.HasSuffix(p, ".db.gz"), strings.HasSuffix(p, ".db") && s.CompressBackups:
			if s.enc == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// RecompressBackup rewrites one older backup in the compressed form, with
// the rebuildable caches left out. The new file is checked, its rows must
// match, and only then does it replace the old one, keeping its date. A
// .btbak keeps its name; a plain .db or .db.gz becomes .db.zst.
func (s *Store) RecompressBackup(ctx context.Context, path string) (Recompressed, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	r := Recompressed{Name: filepath.Base(path)}
	info, err := os.Stat(path)
	if err != nil {
		return r, err // rotated out since it was listed
	}
	r.Before = info.Size()
	work, err := workDir(filepath.Dir(path))
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(work)
	plain := filepath.Join(work, archiveDB)
	defer wipeFile(plain)

	encrypted := strings.HasSuffix(path, ".btbak")
	switch {
	case encrypted:
		if s.enc == nil {
			return r, errors.New("encryption is off, so this backup can't be opened")
		}
		sealed := filepath.Join(work, "sealed.db")
		defer removeDBFiles(sealed)
		isPlain, err := vault.OpenFile(path, sealed, s.enc.Key)
		if err != nil {
			return r, err
		}
		if isPlain {
			return r, errors.New("this backup is already compressed")
		}
		src, err := sql.Open("sqlite3", mustDSN(sealed, s.enc.Key, "mode=ro"))
		if err != nil {
			return r, err
		}
		target, err := sqliteDSN(plain, nil, "vfs=os")
		if err == nil {
			_, err = src.ExecContext(ctx, `VACUUM INTO ?`, target)
		}
		src.Close()
		removeDBFiles(sealed)
		if err != nil {
			return r, errors.New("couldn't make a working copy; check free disk space")
		}
	case strings.HasSuffix(path, ".db.gz"):
		if err := gunzipFile(path, plain); err != nil {
			return r, errors.New("the file is incomplete or damaged")
		}
	case strings.HasSuffix(path, ".db"):
		b, err := os.ReadFile(path)
		if err != nil {
			return r, err
		}
		if err := os.WriteFile(plain, b, 0o600); err != nil {
			return r, err
		}
	default:
		return r, errors.New("this kind of backup isn't recompressed")
	}
	before, err := countAfterCheck(ctx, plain, nil)
	if err != nil {
		return r, err
	}
	if err := trimRebuildable(ctx, plain); err != nil {
		return r, err
	}
	want, err := countAfterCheck(ctx, plain, nil)
	if err != nil {
		return r, err
	}
	if before == 0 {
		return r, errors.New("this backup holds no rows, so it was left as it is")
	}

	dst := path
	if !encrypted {
		dst = strings.TrimSuffix(strings.TrimSuffix(path, ".gz"), ".db") + ".db.zst"
	}
	next := filepath.Join(filepath.Dir(path), ".recompress-"+filepath.Base(dst))
	os.Remove(next)
	defer os.Remove(next)
	if encrypted {
		err = vault.SealCompressed(plain, next, s.enc.Vault, s.enc.Key)
	} else {
		err = zstdFile(plain, next)
	}
	if err != nil {
		return r, err
	}

	// Open the new file as a restore would; its rows must match.
	check := filepath.Join(work, "check.db")
	defer wipeFile(check)
	if encrypted {
		if _, err := vault.OpenFile(next, check, s.enc.Key); err != nil {
			return r, err
		}
	} else if err := unzstdFile(next, check); err != nil {
		return r, err
	}
	got, err := countAfterCheck(ctx, check, nil)
	if err != nil {
		return r, err
	}
	if got != want {
		return r, fmt.Errorf("the new copy has %d rows, not %d, so the old backup was kept", got, want)
	}
	if _, err := os.Stat(path); err != nil {
		return r, err // rotated out while this ran: don't bring it back
	}
	if err := os.Rename(next, dst); err != nil {
		return r, err
	}
	_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
	if dst != path {
		os.Remove(path)
	}
	if fi, err := os.Stat(dst); err == nil {
		r.After = fi.Size()
	}
	r.Name = filepath.Base(dst)
	s.recordCheck(ctx, dst, BackupCheck{At: time.Now().Unix(), OK: true, Rows: got})
	s.forgetOldChecks(ctx)
	return r, nil
}

func mustDSN(path string, key []byte, extra string) string {
	dsn, _ := sqliteDSN(path, key, extra)
	return dsn
}

// CleanLeftovers removes what a backup interrupted by a crash or an
// out-of-memory kill can leave behind: half-written backups in the backups
// folder, and private work folders holding a plain copy of the database,
// which are wiped before they are removed. Call it once at start, before any
// backup runs.
func (s *Store) CleanLeftovers() int {
	n := 0
	dir := filepath.Join(s.dir, "backups")
	for _, g := range []string{".recompress-*", "*.partial", ".work-*"} {
		m, _ := filepath.Glob(filepath.Join(dir, g))
		for _, p := range m {
			wipeTree(p)
			n++
		}
	}
	m, _ := filepath.Glob(filepath.Join(os.TempDir(), "backtrackarr-*"))
	for _, p := range m {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			wipeTree(p)
			n++
		}
	}
	return n
}

// wipeTree overwrites every file under p, then removes it all.
func wipeTree(p string) {
	_ = filepath.WalkDir(p, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			wipeFile(path)
		}
		return nil
	})
	os.RemoveAll(p)
}
