package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func TestHealthCheckTidiesAndTestsBackups(t *testing.T) {
	ctx := context.Background()
	eng, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{BackupKeep: 3, BackupEvery: "1 day"})
	if eng.LastHealth(ctx) != nil {
		t.Fatal("no report before the first check")
	}
	st.DB.Exec(`INSERT INTO auth_sessions(id_hash,user,created_at,seen_at,expires_at) VALUES('old','admin',1,1,2),('new','admin',1,1,?)`, time.Now().Add(time.Hour).Unix())
	if err := eng.BackupNow(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	if err := eng.HealthCheck(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	r := eng.LastHealth(ctx)
	if r == nil || r.Damaged != "" || !r.Thorough || r.LastDeep == 0 || r.Stats.Size == 0 {
		t.Fatalf("report: %+v", r)
	}
	did := strings.Join(r.Did, " | ")
	if !strings.Contains(did, "Removed 1 expired sign-in") || !strings.Contains(did, "tested all 1 backups") {
		t.Fatalf("upkeep: %s", did)
	}
	var left int
	st.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions`).Scan(&left)
	if left != 1 {
		t.Fatalf("only the expired sign-in should go, %d left", left)
	}
	if len(eng.Alerts(ctx)) != 0 || eng.Damaged(ctx) {
		t.Fatalf("a healthy check raises nothing: %v", eng.Alerts(ctx))
	}

	// A backup that goes bad on disk is caught by the next test and shown everywhere.
	list := st.Backups(ctx)
	os.WriteFile(list[0].Path, []byte("ruined"), 0o600)
	if err := eng.VerifyBackups(ctx, noReport); err == nil {
		t.Fatal("a ruined backup must fail its test")
	}
	if a := eng.Alerts(ctx); len(a) != 1 || !strings.Contains(a[0], "1 of your 1 backups failed") {
		t.Fatalf("alerts: %v", a)
	}
	if eng.LastGoodBackup(ctx) != "" {
		t.Fatal("a failed backup isn't a good one")
	}
	// A fresh backup and another test clear it.
	os.Remove(list[0].Path)
	if err := eng.BackupNow(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	if err := eng.VerifyBackups(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	if len(eng.Alerts(ctx)) != 0 || eng.LastGoodBackup(ctx) == "" {
		t.Fatalf("alerts should clear: %v", eng.Alerts(ctx))
	}

	// A daily check within the week is the quick kind and doesn't re-test backups.
	if err := eng.HealthCheck(ctx, false, noReport); err != nil {
		t.Fatal(err)
	}
	if r := eng.LastHealth(ctx); r.Thorough || r.GrowthDay != 0 {
		t.Fatalf("second check: %+v", r)
	}
}

func TestBackupFailureRaisesAnAlert(t *testing.T) {
	ctx := context.Background()
	eng, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{BackupKeep: 3})
	// A file where the backups folder should be: the backup can't be written.
	if err := eng.BackupNow(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Dir(st.Backups(ctx)[0].Path)
	os.RemoveAll(folder)
	os.WriteFile(folder, []byte("in the way"), 0o600)
	if err := eng.BackupNow(ctx, noReport); err == nil {
		t.Fatal("the backup should fail")
	}
	if a := eng.Alerts(ctx); len(a) != 1 || !strings.HasPrefix(a[0], "The last backup failed") {
		t.Fatalf("alerts: %v", a)
	}
	os.Remove(folder)
	if err := eng.BackupNow(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	if len(eng.Alerts(ctx)) != 0 {
		t.Fatal("a good backup clears the alert")
	}
}

func TestNextHealthIsInTheSmallHours(t *testing.T) {
	loc := time.FixedZone("x", -6*3600)
	now := time.Date(2026, 11, 29, 15, 0, 0, 0, loc)
	if d := nextHealth(0, now); d != 10*time.Minute {
		t.Fatalf("first check: %v", d)
	}
	// Checked at 4 this morning: next is 4 tomorrow morning.
	last := time.Date(2026, 11, 29, 4, 0, 0, 0, loc)
	if got := now.Add(nextHealth(last.Unix(), now)); !got.Equal(time.Date(2026, 11, 30, 4, 0, 0, 0, loc)) {
		t.Fatalf("next: %v", got)
	}
	// Checked by hand at 3 this afternoon: tonight's is skipped, not doubled up.
	if got := now.Add(nextHealth(now.Unix(), now)); !got.Equal(time.Date(2026, 12, 1, 4, 0, 0, 0, loc)) {
		t.Fatalf("after a manual check: %v", got)
	}
	// Long overdue: it runs soon rather than waiting for 4 a.m.
	if got := nextHealth(last.AddDate(0, 0, -5).Unix(), time.Date(2026, 11, 29, 3, 55, 0, 0, loc)); got != 10*time.Minute {
		t.Fatalf("overdue near 4: %v", got)
	}
}
