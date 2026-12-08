package store

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/sevenzip"
)

func TestStandardBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	key := writeKeyFile(t, 1)
	st := openEncrypted(t, dir, key)
	defer st.Close()
	addPlay(t, st, "SecretTitle")
	rec, _ := st.PendingRecoveryKey(ctx)

	// Until the recovery key is saved for backups, the older format is used.
	if st.StandardBackups(ctx) {
		t.Fatal("standard backups shouldn't be on yet")
	}
	if err := st.EnableStandardBackups(ctx, "AAAA-BBBB"); err == nil {
		t.Fatal("a wrong recovery key must be refused")
	}
	// Typed in lower case without dashes: still accepted, and saved the standard way.
	if err := st.EnableStandardBackups(ctx, strings.ToLower(strings.ReplaceAll(rec, "-", ""))); err != nil {
		t.Fatal(err)
	}
	name, err := st.Backup(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(name, ".7z") {
		t.Fatalf("backup name %s", name)
	}
	raw, _ := os.ReadFile(name)
	if bytes.Contains(raw, []byte("SecretTitle")) || bytes.Contains(raw, []byte(sqliteMagic)) || bytes.Contains(raw, []byte(rec)) {
		t.Fatal("the backup shows its contents or its password")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "backups", "*.partial*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}

	// Anyone with the recovery key can read it, without BackTrackarr.
	r, err := sevenzip.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range r.Files {
		names[f.Name] = true
	}
	for _, want := range []string{"README.txt", "backtrackarr.db", "manifest.json", "csv/history.csv", "json/history.json", "csv/ratings.csv", "csv/comics.csv", "csv/books.csv", "csv/games.csv", "csv/lists.csv"} {
		if !names[want] {
			t.Errorf("backup is missing %s", want)
		}
	}
	var out bytes.Buffer
	if err := r.Extract("csv/history.csv", rec, &out); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(out.String()), "\n"); len(lines) != 2 || !strings.HasPrefix(lines[0], "watched_at,user,kind,title") ||
		!strings.HasPrefix(lines[1], "2023-11-14T22:13:20Z,me,movie,SecretTitle") {
		t.Fatalf("history.csv:\n%s", out.String())
	}
	out.Reset()
	r.Extract("json/history.json", rec, &out)
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0]["title"] != "SecretTitle" || rows[0]["season"] != nil {
		t.Fatalf("history.json: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := r.Extract("README.txt", "", &out); err != nil || !strings.Contains(out.String(), "recovery key") {
		t.Fatalf("the readme must open without a password: %v", err)
	}
	out.Reset()
	if err := r.Extract("backtrackarr.db", rec, &out); err != nil || !bytes.HasPrefix(out.Bytes(), []byte(sqliteMagic)) {
		t.Fatalf("the database inside should be ordinary SQLite: %v", err)
	}
	r.Close()

	// It is listed as checked, and a damaged copy is caught.
	list := st.Backups(ctx)
	if len(list) != 1 || list[0].Format != "standard" || list[0].Check == nil || !list[0].Check.OK {
		t.Fatalf("list: %+v", list)
	}
	if c := st.VerifyBackup(ctx, name); !c.OK || c.Rows == 0 {
		t.Fatalf("a good backup failed its check: %+v", c)
	}
	bad := append([]byte{}, raw...)
	bad[len(bad)/2] ^= 0xFF
	badName := filepath.Join(dir, "backups", "backtrackarr-20000101-000000.7z")
	os.WriteFile(badName, bad, 0o600)
	if c := st.VerifyBackup(ctx, badName); c.OK {
		t.Fatal("a damaged backup passed its check")
	}
	if list := st.Backups(ctx); len(list) != 2 || list[1].Check == nil || list[1].Check.OK {
		t.Fatalf("the damaged one should show as failed: %+v", list)
	}
	os.Remove(badName)

	// New server, new key file: the recovery key restores it.
	next := t.TempDir()
	newKey := writeKeyFile(t, 9)
	if err := RestoreBackup(ctx, next, name, newKey, ""); err == nil {
		t.Fatal("restored without a usable key")
	}
	if err := RestoreBackup(ctx, next, name, newKey, rec); err != nil {
		t.Fatal(err)
	}
	got := openEncrypted(t, next, newKey)
	if playCount(t, got) != 1 {
		t.Fatal("play missing after restore")
	}
	if !got.StandardBackups(ctx) {
		t.Fatal("the restored server should keep writing standard backups")
	}
	got.Close()
	if b, _ := os.ReadFile(filepath.Join(next, dbFileName)); bytes.Contains(b, []byte("SecretTitle")) || bytes.HasPrefix(b, []byte(sqliteMagic)) {
		t.Fatal("the restored database must be encrypted")
	}
	// Same server, same key file: no recovery key needed.
	again := t.TempDir()
	if err := RestoreBackup(ctx, again, name, key, ""); err != nil {
		t.Fatal(err)
	}

	// Older formats still count toward the keep limit, and old check results are dropped.
	st.DisableStandardBackups(ctx)
	if n, err := st.Backup(ctx, 1); err != nil || !strings.HasSuffix(n, ".btbak") {
		t.Fatalf("back to the older format: %s %v", n, err)
	}
	if list := st.Backups(ctx); len(list) != 1 || list[0].Format != "encrypted" || list[0].Check == nil || !list[0].Check.OK {
		t.Fatalf("after rotation: %+v", list)
	}
}

func TestSavingTheRecoveryKeyTurnsOnStandardBackups(t *testing.T) {
	ctx := context.Background()
	st := openEncrypted(t, t.TempDir(), writeKeyFile(t, 1))
	defer st.Close()
	if err := st.ClearRecoveryKey(ctx); err != nil {
		t.Fatal(err)
	}
	if !st.StandardBackups(ctx) {
		t.Fatal("confirming the recovery key should turn on standard backups")
	}
	if rec, _ := st.PendingRecoveryKey(ctx); rec != "" {
		t.Fatal("the pending copy should be gone")
	}
}

func TestPlainBackupIsChecked(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.CompressBackups = true
	addPlay(t, st, "Title")
	name, err := st.Backup(ctx, 2)
	if err != nil || !strings.HasSuffix(name, ".db.zst") {
		t.Fatalf("%s %v", name, err)
	}
	if list := st.Backups(ctx); len(list) != 1 || list[0].Format != "plain" || list[0].Check == nil || !list[0].Check.OK || list[0].Check.Rows == 0 {
		t.Fatalf("list: %+v", list)
	}
	os.WriteFile(name, []byte("not a backup"), 0o600)
	if c := st.VerifyBackup(ctx, name); c.OK {
		t.Fatal("a ruined file passed")
	}
}

func TestDamageIsFound(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400; i++ {
		addPlay(t, st, strings.Repeat("Title", 20)+string(rune('a'+i%26))+strings.Repeat("x", i))
	}
	if err := st.CheckLive(ctx, true); err != nil {
		t.Fatalf("a good database failed: %v", err)
	}
	if d, err := st.DBStats(ctx); err != nil || d.Size == 0 || d.Pages == 0 || d.PageSize == 0 {
		t.Fatalf("stats: %+v %v", d, err)
	}
	st.TrimWAL(ctx)
	st.Close()
	// Scribble over the middle of the file, as a failing disk would.
	p := filepath.Join(dir, dbFileName)
	raw, _ := os.ReadFile(p)
	for i := len(raw) / 2; i < len(raw)/2+8192 && i < len(raw); i++ {
		raw[i] = 0x5A
	}
	os.WriteFile(p, raw, 0o600)
	if err := fullCheck(ctx, p, nil); err == nil {
		t.Fatal("damage went unnoticed")
	}
}
