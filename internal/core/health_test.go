package core

import (
	"context"
	"errors"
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
	if a := eng.Alerts(ctx); len(a) != 1 || !strings.HasPrefix(a[0], "The backup from ") || !strings.Contains(a[0], "failed its test: ") || strings.Contains(a[0], "\n") {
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
	if d := nextHealth(0, false, now); d != 10*time.Minute {
		t.Fatalf("first check: %v", d)
	}
	// Checked at 4 this morning: next is 4 tomorrow morning.
	last := time.Date(2026, 11, 29, 4, 0, 0, 0, loc)
	if got := now.Add(nextHealth(last.Unix(), false, now)); !got.Equal(time.Date(2026, 11, 30, 4, 0, 0, 0, loc)) {
		t.Fatalf("next: %v", got)
	}
	// Checked by hand at 3 this afternoon: tonight's is skipped, not doubled up.
	if got := now.Add(nextHealth(now.Unix(), false, now)); !got.Equal(time.Date(2026, 12, 1, 4, 0, 0, 0, loc)) {
		t.Fatalf("after a manual check: %v", got)
	}
	// That one was cut off by a restart: tonight carries on with it.
	if got := now.Add(nextHealth(now.Unix(), true, now)); !got.Equal(time.Date(2026, 11, 30, 4, 0, 0, 0, loc)) {
		t.Fatalf("after a check that was cut off: %v", got)
	}
	// A night was missed: it runs soon after start, at any hour.
	if got := nextHealth(last.AddDate(0, 0, -4).Unix(), false, now); got != 10*time.Minute {
		t.Fatalf("missed nights: %v", got)
	}
	// Long overdue: it runs soon rather than waiting for 4 a.m.
	if got := nextHealth(last.AddDate(0, 0, -5).Unix(), false, time.Date(2026, 11, 29, 3, 55, 0, 0, loc)); got != 10*time.Minute {
		t.Fatalf("overdue near 4: %v", got)
	}
}

// The app can be stopped in the middle of the weekly check. Tonight's result
// is kept, the page can say the rest is missing, and the next check tests
// only the backups that one didn't reach.
func TestCutOffHealthCheckCarriesOn(t *testing.T) {
	ctx := context.Background()
	eng, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{BackupKeep: 9, BackupEvery: "1 day"})
	if err := eng.BackupNow(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	first := st.Backups(ctx)[0]
	raw, _ := os.ReadFile(first.Path)
	ext := first.Name[strings.Index(first.Name, "."):]
	for _, n := range []string{"20200101-000000", "20200102-000000"} {
		os.WriteFile(filepath.Join(filepath.Dir(first.Path), "backtrackarr-"+n+ext), raw, 0o600)
	}
	st.DB.Exec(`UPDATE kv SET v='{"at":1,"ok":true}' WHERE k LIKE '%'||?`, first.Name)

	run, stop := context.WithCancel(ctx)
	defer stop()
	err := eng.HealthCheck(run, false, func(msg string) {
		if strings.HasPrefix(msg, "testing backup 2") {
			stop()
		}
	})
	if err == nil {
		t.Fatal("it was cut off")
	}
	r := eng.LastHealth(ctx)
	if r == nil || r.DeepFrom == 0 || r.LastDeep != 0 || r.Thorough || r.Stats.Size == 0 || r.Late() {
		t.Fatalf("a cut-off check must leave tonight's result: %+v", r)
	}
	for _, b := range st.Backups(ctx) {
		if b.Check != nil && !b.Check.OK {
			t.Fatalf("a test that was cut off says nothing about the backup: %+v", b.Check)
		}
	}
	var tested []string
	if err := eng.HealthCheck(ctx, false, func(msg string) {
		if strings.HasPrefix(msg, "testing backup") {
			tested = append(tested, msg)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if r = eng.LastHealth(ctx); r.DeepFrom != 0 || r.LastDeep == 0 || !r.Thorough {
		t.Fatalf("finished: %+v", r)
	}
	if len(tested) == 0 || strings.HasPrefix(tested[0], "testing backup 1") || tested[len(tested)-1] != "testing backup 3 of 3" {
		t.Fatalf("tested again: %q", tested)
	}
	if a := eng.Alerts(ctx); len(a) != 0 {
		t.Fatalf("alerts: %q", a)
	}
	// Check now always tests everything.
	tested = nil
	if err := eng.HealthCheck(ctx, true, func(msg string) {
		if strings.HasPrefix(msg, "testing backup") {
			tested = append(tested, msg)
		}
	}); err != nil || len(tested) != 3 {
		t.Fatalf("%v %q", err, tested)
	}
}

func TestHealthCheckSaysWhenItCantSave(t *testing.T) {
	ctx := context.Background()
	eng, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{})
	st.DB.Exec(`CREATE TRIGGER nosave BEFORE INSERT ON kv WHEN new.k='health|report' BEGIN SELECT RAISE(ABORT,'disk trouble'); END`)
	if err := eng.HealthCheck(ctx, false, noReport); err == nil || !strings.Contains(err.Error(), "couldn't be saved") {
		t.Fatalf("a lost result must be reported: %v", err)
	}
}

// A copy that comes out damaged is made again, and one that fails to read is
// read again. Neither is a failure, but Health keeps note of both.
func TestDamagedCopyIsMadeAgain(t *testing.T) {
	ctx := context.Background()
	eng, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{BackupKeep: 2})
	flips := map[string]int{}
	st.CheckHook = func(what string) error {
		if flips[what] > 0 {
			flips[what]--
			return errors.New("*** in database main ***\nTree 4 page 30012 cell 80: Offset 18200 out of range 304..4092")
		}
		return nil
	}
	flips["copy"] = 1
	if err := eng.BackupNow(ctx, noReport); err != nil {
		t.Fatalf("the second copy was fine: %v", err)
	}
	if n := len(st.BackupDamaged(ctx)); n != 1 || len(eng.Alerts(ctx)) != 0 {
		t.Fatalf("noted %d, alerts %v", n, eng.Alerts(ctx))
	}
	flips["test"] = 1
	if err := eng.VerifyBackups(ctx, noReport); err != nil {
		t.Fatalf("it read fine the second time: %v", err)
	}
	if b := st.Backups(ctx)[0]; !b.Check.OK || !strings.Contains(b.Check.First, "18200") || len(st.BackupDamaged(ctx)) != 2 {
		t.Fatalf("%+v", b.Check)
	}
	// Twice in a row is a failure.
	flips["copy"] = 2
	if err := eng.BackupNow(ctx, noReport); err == nil {
		t.Fatal("two damaged copies should fail")
	}
	if a := eng.Alerts(ctx); len(a) != 1 || !strings.HasPrefix(a[0], "The last backup failed") {
		t.Fatal(a)
	}
}

// The warning about a bad backup goes when that backup does, and a test that
// is cut off blames nobody.
func TestBackupWarningGoesWithTheBackup(t *testing.T) {
	ctx := context.Background()
	eng, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{BackupKeep: 1})
	if err := eng.BackupNow(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	cut, stop := context.WithCancel(ctx)
	st.CheckHook = func(string) error { stop(); return errors.New("interrupted") }
	if err := eng.VerifyBackups(cut, noReport); !errors.Is(err, context.Canceled) || len(eng.Alerts(ctx)) != 0 {
		t.Fatalf("%v, alerts %v", err, eng.Alerts(ctx))
	}
	st.CheckHook = nil
	old := st.Backups(ctx)[0].Path
	os.WriteFile(old, []byte("ruined"), 0o600)
	if eng.VerifyBackups(ctx, noReport) == nil || len(eng.Alerts(ctx)) != 1 {
		t.Fatal("a ruined backup should be warned about")
	}
	time.Sleep(1100 * time.Millisecond) // names hold the second they were made
	if err := eng.BackupNow(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil || len(eng.Alerts(ctx)) != 0 {
		t.Fatalf("the bad one is gone, so is its warning: %v", eng.Alerts(ctx))
	}
}
