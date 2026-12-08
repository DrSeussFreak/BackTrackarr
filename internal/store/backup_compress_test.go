package store

import (
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/vault"
)

func fileSize(t *testing.T, p string) int64 {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

// An encrypted backup is compressed before it is sealed, leaves out the
// rebuildable caches, and still restores whole.
func TestEncryptedBackupIsCompressedAndSkipsCaches(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	key := writeKeyFile(t, 1)
	plain, _ := Open(dir)
	for i := 0; i < 300; i++ {
		addPlay(t, plain, fmt.Sprintf("Title%03d", i))
	}
	plain.Close()
	st := openEncrypted(t, dir, key)
	defer st.Close()
	rec, _ := st.PendingRecoveryKey(ctx)
	blob := strings.Repeat(`{"overview":"A long cached summary from TMDB."}`, 200)
	for i := 0; i < 200; i++ {
		_ = st.SetKV(ctx, fmt.Sprintf("info2|movie|%d|2026-12", i), blob)
		_ = st.SetKV(ctx, fmt.Sprintf("ai_models|p%d", i), blob)
	}
	_ = st.SetKV(ctx, "people|keep-me", "kept")
	_, _ = st.DB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)

	name, err := st.Backup(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(name, ".btbak") {
		t.Fatalf("backup name %s", name)
	}
	if isPlain, err := vault.BackupIsPlain(name); err != nil || !isPlain {
		t.Fatalf("expected a compressed backup: %v %v", isPlain, err)
	}
	if db, bak := fileSize(t, filepath.Join(dir, dbFileName)), fileSize(t, name); bak*5 > db {
		t.Fatalf("backup %d bytes is not much smaller than the %d-byte database", bak, db)
	}
	if c := st.VerifyBackup(ctx, name); !c.OK {
		t.Fatalf("check failed: %s", c.Problem)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "backups", "*.partial*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}

	next := t.TempDir()
	if err := RestoreBackup(ctx, next, name, writeKeyFile(t, 9), rec); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(next, "*.restoring*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	got := openEncrypted(t, next, writeKeyFile(t, 9))
	defer got.Close()
	if playCount(t, got) != 300 {
		t.Fatal("plays missing after restore")
	}
	if v, _ := got.GetKV(ctx, "people|keep-me"); v != "kept" {
		t.Fatal("a setting that isn't a cache was dropped")
	}
	if v, _ := got.GetKV(ctx, "info2|movie|1|2026-12"); v != "" {
		t.Fatal("a cache was kept in the backup")
	}
	if v, _ := got.GetKV(ctx, "ai_models|p1"); v != "" {
		t.Fatal("ai_models cache was kept in the backup")
	}
	// The live database keeps its caches.
	if v, _ := st.GetKV(ctx, "info2|movie|1|2026-12"); v == "" {
		t.Fatal("the live cache was touched")
	}
}

// Backups made before compression (the page-encrypted database sealed as it
// is) still check and restore.
func TestOldUncompressedBackupStillRestores(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	key := writeKeyFile(t, 1)
	plain, _ := Open(dir)
	addPlay(t, plain, "OldFormat")
	plain.Close()
	st := openEncrypted(t, dir, key)
	defer st.Close()
	rec, _ := st.PendingRecoveryKey(ctx)
	if err := os.MkdirAll(filepath.Join(dir, "backups"), 0o755); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "backups", "old.tmp")
	target, err := sqliteDSN(tmp, st.enc.Key, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, `VACUUM INTO ?`, target); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "backups", "backtrackarr-20200101-000000.btbak")
	if err := vault.SealFile(tmp, old, st.enc.Vault, st.enc.Key); err != nil {
		t.Fatal(err)
	}
	removeDBFiles(tmp)
	if isPlain, _ := vault.BackupIsPlain(old); isPlain {
		t.Fatal("an old backup was read as compressed")
	}
	if c := st.VerifyBackup(ctx, old); !c.OK {
		t.Fatalf("old backup failed its check: %s", c.Problem)
	}
	next := t.TempDir()
	if err := RestoreBackup(ctx, next, old, writeKeyFile(t, 9), rec); err != nil {
		t.Fatal(err)
	}
	got := openEncrypted(t, next, writeKeyFile(t, 9))
	defer got.Close()
	if playCount(t, got) != 1 {
		t.Fatal("play missing after restoring an old backup")
	}
}

// Unencrypted backups made with gzip before zstd still check.
func TestOldGzipBackupStillChecks(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.CompressBackups = false
	addPlay(t, st, "Gz")
	name, err := st.Backup(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	gz := filepath.Join(filepath.Dir(name), "backtrackarr-20200101-000000.db.gz")
	if err := gzipForTest(name, gz); err != nil {
		t.Fatal(err)
	}
	if c := st.VerifyBackup(ctx, gz); !c.OK {
		t.Fatalf("old gzip backup failed: %s", c.Problem)
	}
}

func gzipForTest(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(f)
	if _, err := zw.Write(b); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return f.Close()
}

// An older, uncompressed .btbak is rewritten compressed under the same name
// and date, without its caches, and still restores.
func TestRecompressOldEncryptedBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	key := writeKeyFile(t, 1)
	plain, _ := Open(dir)
	for i := 0; i < 200; i++ {
		addPlay(t, plain, fmt.Sprintf("Old%03d", i))
	}
	plain.Close()
	st := openEncrypted(t, dir, key)
	defer st.Close()
	rec, _ := st.PendingRecoveryKey(ctx)
	_ = st.SetKV(ctx, "info2|movie|1|2026-12", strings.Repeat("cached ", 5000))
	_ = st.SetKV(ctx, "people|keep", "kept")
	os.MkdirAll(filepath.Join(dir, "backups"), 0o755)
	tmp := filepath.Join(dir, "backups", "old.tmp")
	target, _ := sqliteDSN(tmp, st.enc.Key, "")
	if _, err := st.DB.ExecContext(ctx, `VACUUM INTO ?`, target); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "backups", "backtrackarr-20200101-000000.btbak")
	if err := vault.SealFile(tmp, old, st.enc.Vault, st.enc.Key); err != nil {
		t.Fatal(err)
	}
	removeDBFiles(tmp)
	when := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	os.Chtimes(old, when, when)

	if got := st.OldUncompressedBackups(); len(got) != 1 || got[0] != old {
		t.Fatalf("old backups: %v", got)
	}
	r, err := st.RecompressBackup(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	if r.After*3 > r.Before || r.Name != filepath.Base(old) {
		t.Fatalf("not much smaller, or renamed: %+v", r)
	}
	if fi, _ := os.Stat(old); !fi.ModTime().Equal(when) {
		t.Fatalf("date changed to %v", fi.ModTime())
	}
	if isPlain, _ := vault.BackupIsPlain(old); !isPlain {
		t.Fatal("not compressed")
	}
	if len(st.OldUncompressedBackups()) != 0 {
		t.Fatal("still listed as old")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "backups", ".recompress-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	if c := st.VerifyBackup(ctx, old); !c.OK {
		t.Fatalf("check: %s", c.Problem)
	}
	if _, err := st.RecompressBackup(ctx, old); err == nil {
		t.Fatal("recompressed twice")
	}
	next := t.TempDir()
	if err := RestoreBackup(ctx, next, old, writeKeyFile(t, 9), rec); err != nil {
		t.Fatal(err)
	}
	got := openEncrypted(t, next, writeKeyFile(t, 9))
	defer got.Close()
	if playCount(t, got) != 200 {
		t.Fatal("plays missing")
	}
	if v, _ := got.GetKV(ctx, "people|keep"); v != "kept" {
		t.Fatal("setting dropped")
	}
	if v, _ := got.GetKV(ctx, "info2|movie|1|2026-12"); v != "" {
		t.Fatal("cache kept")
	}
}

// An unencrypted .db.gz becomes .db.zst.
func TestRecompressOldGzipBackup(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for i := 0; i < 50; i++ {
		addPlay(t, st, fmt.Sprintf("Gz%02d", i))
	}
	st.CompressBackups = false
	name, err := st.Backup(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	gz := filepath.Join(filepath.Dir(name), "backtrackarr-20200101-000000.db.gz")
	if err := gzipForTest(name, gz); err != nil {
		t.Fatal(err)
	}
	os.Remove(name)
	st.CompressBackups = true
	if got := st.OldUncompressedBackups(); len(got) != 1 || got[0] != gz {
		t.Fatalf("old backups: %v", got)
	}
	r, err := st.RecompressBackup(ctx, gz)
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != "backtrackarr-20200101-000000.db.zst" {
		t.Fatalf("name %s", r.Name)
	}
	if _, err := os.Stat(gz); err == nil {
		t.Fatal("the .gz was left behind")
	}
	if c := st.VerifyBackup(ctx, filepath.Join(filepath.Dir(gz), r.Name)); !c.OK || c.Rows == 0 {
		t.Fatalf("check: %+v", c)
	}
}
