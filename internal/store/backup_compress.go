package store

import (
	"bufio"
	"context"
	"database/sql"
	"io"
	"os"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// rebuildableKV are saved answers from other services (TMDB, OMDb, Comic
// Vine, Google Books, AI model lists). Each is fetched again when it is
// missing, so backups leave them out to stay small.
var rebuildableKV = []string{
	"info2|",     // TMDB title details
	"details2|",  // recommendation details
	"providers|", // where a title streams
	"omdb|",      // OMDb ratings
	"cv|",        // Comic Vine
	"gb|",        // Google Books
	"tvlist|",    // a show's full episode list
	"ai_models|", // the AI providers' model lists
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

// zstdFile compresses src into dst with zstd's strongest setting. It is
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
	zw, err := zstd.NewWriter(out, zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithWindowSize(64<<20), zstd.WithEncoderConcurrency(1))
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
	zr, err := zstd.NewReader(bufio.NewReaderSize(in, 256<<10), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(1<<30))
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
