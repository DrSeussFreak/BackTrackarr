package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Health checks run once a day in the small hours: the database is checked,
// tidied when that is safe, and once a week every backup is opened as a
// restore would open it. Anything that needs a person shows on every page.

const (
	healthReportKey = "health|report"
	healthSizesKey  = "health|sizes"
	healthAlertKey  = "health|alerts"

	healthHour      = 4        // local time
	bigWAL          = 64 << 20 // trimmed above this
	wasteToCompact  = 64 << 20 // compacted when this much, and a quarter of the file, is empty
	stuckAfter      = 24 * time.Hour
	thoroughEvery   = 7 * 24 * time.Hour
	lowDiskMinimum  = 1 << 30
	sizeHistoryDays = 90
	healthLate      = 48 * time.Hour     // a nightly check has been missed
	deepCarryOn     = 3 * 24 * time.Hour // a cut-off thorough check is picked up this long
)

// HealthReport is what the last check found and did.
type HealthReport struct {
	At        int64         `json:"at"`
	Thorough  bool          `json:"thorough"`
	LastDeep  int64         `json:"last_deep"`           // last thorough check and backup test
	DeepFrom  int64         `json:"deep_from,omitempty"` // when a thorough check began that hasn't finished
	Damaged   string        `json:"damaged,omitempty"`
	Stats     store.DBStats `json:"stats"`
	Growth    int64         `json:"growth"`      // bytes over GrowthDays
	GrowthDay int           `json:"growth_days"` // days that covers
	Did       []string      `json:"did,omitempty"`
	Warnings  []string      `json:"warnings,omitempty"`
	Skipped   string        `json:"skipped,omitempty"` // why upkeep didn't run
}

type healthState struct {
	mu     sync.Mutex
	saveMu sync.Mutex // one save of the alerts at a time, outside mu
	loaded bool
	alerts map[string]string // db | backup | verify -> one plain sentence
	busy   bool
}

func (e *Engine) loadAlerts(ctx context.Context) {
	h := &e.health
	if h.loaded {
		return
	}
	h.alerts = map[string]string{}
	if v, _ := e.st.GetKV(ctx, healthAlertKey); v != "" {
		_ = json.Unmarshal([]byte(v), &h.alerts)
	}
	h.loaded = true
}

// criticalAlert are the alerts that mean data is lost or could be. They show
// even when "Something needs attention" is muted.
var criticalAlert = map[string]bool{"db": true, "backup": true, "verify": true}

// setAlert raises or (with an empty message) clears one alert.
//
// The alerts are saved outside mu: every page reads them, and a save can
// wait up to the busy timeout behind another writer, which made the first
// pages after a restart hang while startup jobs were writing.
func (e *Engine) setAlert(ctx context.Context, kind, msg string) {
	h := &e.health
	h.mu.Lock()
	e.loadAlerts(ctx)
	if h.alerts[kind] == msg {
		h.mu.Unlock()
		return
	}
	announce := false
	if msg == "" {
		delete(h.alerts, kind)
	} else {
		h.alerts[kind] = msg
		announce = !strings.HasPrefix(kind, "notify|") // a failing channel can't announce itself
	}
	h.mu.Unlock()
	if announce { // outside mu too: it is written to the notification center
		e.Notify(Notice{Event: "alert", Title: "Needs attention", Description: msg, URL: "/health", Dedupe: kind + "|" + msg, critical: criticalAlert[kind]})
	}
	// Saves go one at a time, each writing the alerts as they are then, so
	// the last save always holds the latest state.
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	h.mu.Lock()
	b, err := json.Marshal(h.alerts)
	h.mu.Unlock()
	if err == nil {
		_ = e.st.SetKV(context.WithoutCancel(ctx), healthAlertKey, string(b))
	}
}

// Late reports that no check has finished for longer than a night apart.
func (r *HealthReport) Late() bool { return time.Since(time.Unix(r.At, 0)) > healthLate }

// Alerts are the problems that need a person, most serious first. With
// "Something needs attention" muted, only the critical ones.
func (e *Engine) Alerts(ctx context.Context) []string {
	muted := e.KindMuted(ctx, "event|alert") // before the lock: it reads the settings
	h := &e.health
	h.mu.Lock()
	defer h.mu.Unlock()
	e.loadAlerts(ctx)
	var out []string
	for _, k := range []string{"db", "backup", "verify"} {
		if m := h.alerts[k]; m != "" {
			out = append(out, m)
		}
	}
	var rest []string // others, such as a paused notification channel
	for k, m := range h.alerts {
		if !criticalAlert[k] && m != "" && !muted {
			rest = append(rest, m)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

// Damaged reports whether the last check found the database damaged.
func (e *Engine) Damaged(ctx context.Context) bool {
	h := &e.health
	h.mu.Lock()
	defer h.mu.Unlock()
	e.loadAlerts(ctx)
	return h.alerts["db"] != ""
}

// LastHealth is the most recent report, or nil before the first check.
func (e *Engine) LastHealth(ctx context.Context) *HealthReport {
	v, _ := e.st.GetKV(ctx, healthReportKey)
	if v == "" {
		return nil
	}
	var r HealthReport
	if json.Unmarshal([]byte(v), &r) != nil {
		return nil
	}
	return &r
}

// nextHealth is the next 4 a.m. at least 20 hours after the last check; a
// first check, or one that was missed, runs a few minutes after start. One that
// was cut off carries on at the very next 4 a.m.
func nextHealth(last int64, cutOff bool, now time.Time) time.Duration {
	if last == 0 || now.Sub(time.Unix(last, 0)) > healthLate {
		return 10 * time.Minute
	}
	t := time.Unix(last, 0).Add(20 * time.Hour)
	if cutOff || t.Before(now) {
		t = now
	}
	at := time.Date(t.Year(), t.Month(), t.Day(), healthHour, 0, 0, 0, now.Location())
	if at.Before(t) {
		at = at.AddDate(0, 0, 1)
	}
	return max(at.Sub(now), 10*time.Minute)
}

// RunHealth checks the database daily.
func (e *Engine) RunHealth(ctx context.Context) {
	last, cutOff := int64(0), false
	if r := e.LastHealth(ctx); r != nil {
		last, cutOff = r.At, r.DeepFrom > 0
	}
	t := time.NewTimer(nextHealth(last, cutOff, time.Now()))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !e.Jobs.Start(ctx, "health check", func(ctx context.Context, report func(string)) error {
			return e.HealthCheck(ctx, false, report)
		}) {
			e.log.Warn("health: tonight's check didn't start, because an earlier one is still running")
		}
		t.Reset(nextHealth(time.Now().Unix(), false, time.Now()))
	}
}

// otherWork reports whether a job other than the health check is running,
// such as an import.
func (e *Engine) otherWork() bool {
	for _, j := range e.Jobs.List() {
		if j.Running && j.Name != "health check" {
			return true
		}
	}
	return false
}

func mb(n int64) string {
	if n >= 1<<30 {
		return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB"
	}
	return strconv.FormatInt(max(n>>20, 1), 10) + " MB"
}

// HealthCheck checks the database, tidies it when that is safe, and (when
// deep, or once a week) opens every backup to test it. It never repairs
// anything without a fresh backup first.
//
// The quick check comes first and is saved at once, so a thorough one that is
// cut off (the server restarts, say) still leaves tonight's result, and the
// next check carries on with the backups it hadn't reached.
func (e *Engine) HealthCheck(ctx context.Context, deep bool, report func(string)) error {
	h := &e.health
	h.mu.Lock()
	if h.busy {
		h.mu.Unlock()
		return fmt.Errorf("a health check is already running")
	}
	h.busy = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.busy = false
		h.mu.Unlock()
	}()

	now := time.Now()
	r := HealthReport{At: now.Unix()}
	from := now.Unix() // backups tested since then needn't be tested again
	if prev := e.LastHealth(ctx); prev != nil {
		r.LastDeep = prev.LastDeep
		if !deep && prev.DeepFrom > 0 && now.Sub(time.Unix(prev.DeepFrom, 0)) < deepCarryOn {
			from = prev.DeepFrom
		}
	}
	thorough := deep || now.Sub(time.Unix(r.LastDeep, 0)) >= thoroughEvery
	save := func() error {
		b, err := json.Marshal(r)
		if err == nil {
			err = e.st.SetKV(context.WithoutCancel(ctx), healthReportKey, string(b))
		}
		if err != nil {
			return fmt.Errorf("the check's result couldn't be saved: %w", err)
		}
		return nil
	}

	report("checking the database")
	err := e.st.CheckLive(ctx, false)
	if err == nil && thorough {
		r.DeepFrom = from
		r.Stats, _ = e.st.DBStats(ctx)
		r.Growth, r.GrowthDay = e.trackSize(ctx, now, r.Stats.Size)
		if err := save(); err != nil {
			return err
		}
		report("checking the database thoroughly")
		err = e.st.CheckLive(ctx, true)
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.Thorough, r.DeepFrom = thorough, 0
		// Nothing is repaired or tidied from here: a damaged database is left
		// exactly as it is, and no backup is rotated out.
		r.Damaged = err.Error()
		r.Stats, _ = e.st.DBStats(ctx)
		msg := "The database failed its health check. Imports and upkeep are paused so nothing gets worse."
		if good := e.lastGoodBackup(ctx); good != "" {
			msg += " Your last checked backup is " + good + "."
		}
		e.setAlert(ctx, "db", msg+" See Health for what to do.")
		if serr := save(); serr != nil {
			e.log.Error("health", "err", serr)
		}
		e.log.Error("health: database failed its check", "err", err)
		return fmt.Errorf("the database failed its check: %w", err)
	}
	e.setAlert(ctx, "db", "")

	stats, err := e.st.DBStats(ctx)
	if err != nil {
		return err
	}

	// Upkeep, only while nothing else is working.
	if e.otherWork() {
		r.Skipped = "An import or another job was running, so upkeep waits for the next check."
	} else {
		e.st.Optimize(ctx)
		if n, err := e.st.DropExpiredSessions(ctx); err == nil && n > 0 {
			r.Did = append(r.Did, Tidy(fmt.Sprintf("Removed %d expired sign-ins.", n)))
		}
		if stats.WAL > bigWAL {
			report("trimming the write log")
			if err := e.st.TrimWAL(ctx); err == nil {
				r.Did = append(r.Did, "Trimmed a "+mb(stats.WAL)+" write log.")
			}
		}
		if w := stats.Wasted(); w > wasteToCompact && w*4 > stats.Size {
			switch {
			case stats.DiskFree >= 0 && stats.DiskFree < 2*stats.Size:
				r.Warnings = append(r.Warnings, "The database has "+mb(w)+" of empty space, but the disk is too full to compact it safely.")
			default:
				report("backing up before compacting")
				if err := e.BackupNow(ctx, report); err != nil {
					r.Warnings = append(r.Warnings, "Compacting was skipped because the backup before it failed.")
				} else if err := e.st.Compact(ctx); err != nil {
					r.Warnings = append(r.Warnings, "Compacting the database didn't finish: "+err.Error())
				} else {
					r.Did = append(r.Did, "Backed up, then compacted the database and freed "+mb(w)+".")
				}
			}
		}
	}
	for _, j := range e.Jobs.List() {
		if j.State == JobRunning && !j.Stopping && j.Name != "health check" && now.Sub(j.Updated) > stuckAfter {
			if e.Jobs.Stop(j.ID) == nil {
				r.Did = append(r.Did, fmt.Sprintf("Stopped %q, which had made no progress for a day. Start it again from Jobs.", j.Name))
			}
		}
	}

	if thorough {
		list := e.st.Backups(ctx)
		for i, b := range list {
			if !deep && b.Check != nil && b.Check.At >= from {
				continue
			}
			report(fmt.Sprintf("testing backup %d of %d", i+1, len(list)))
			e.st.VerifyBackup(ctx, b.Path)
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if failed, total := e.backupAlert(ctx); failed == 0 && total > 0 {
			r.Did = append(r.Did, Tidy(fmt.Sprintf("Opened and tested %d backups.", total)))
		}
		r.Thorough, r.DeepFrom, r.LastDeep = true, 0, now.Unix()
	} else {
		e.backupAlert(ctx)
	}

	r.Stats, _ = e.st.DBStats(ctx)
	r.Growth, r.GrowthDay = e.trackSize(ctx, now, r.Stats.Size)
	report("measuring what takes the space")
	if err := e.trackSpace(ctx, now); err != nil && ctx.Err() == nil {
		e.log.Warn("health: measuring the database", "err", err)
	}
	if f := r.Stats.DiskFree; f >= 0 && f < max(lowDiskMinimum, 2*r.Stats.Size) {
		r.Warnings = append(r.Warnings, "Only "+mb(f)+" of disk space is free. Backups and compacting need about twice the database's size.")
	}
	if e.cfg.BackupKeep > 0 {
		// A backup that is a quarter of its interval late (at least an hour,
		// so 6 hours for daily ones) is worth knowing about.
		every := e.cfg.BackupInterval()
		if at := e.lastBackupAt(ctx); at > 0 && now.Sub(time.Unix(at, 0)) > every+max(every/4, time.Hour) {
			r.Warnings = append(r.Warnings, "No backup since "+time.Unix(at, 0).Format("Jan 2 15:04")+", though one should be made every "+e.cfg.BackupEvery+". Press Back up now on Health, and check the log for \"backup\".")
		}
	}
	if err := save(); err != nil {
		return err
	}
	report("done")
	return nil
}

func (e *Engine) lastGoodBackup(ctx context.Context) string {
	for _, b := range e.st.Backups(ctx) {
		if b.Check != nil && b.Check.OK && !b.Partial() { // a partial one can't rebuild the server
			return b.Name
		}
	}
	return ""
}

// LastGoodBackup names the newest backup that passed its check.
func (e *Engine) LastGoodBackup(ctx context.Context) string { return e.lastGoodBackup(ctx) }

type sizePoint struct {
	Day  string `json:"d"`
	Size int64  `json:"s"`
}

// trackSize keeps one size a day and returns the growth over up to 30 days.
func (e *Engine) trackSize(ctx context.Context, now time.Time, size int64) (int64, int) {
	var pts []sizePoint
	if v, _ := e.st.GetKV(ctx, healthSizesKey); v != "" {
		_ = json.Unmarshal([]byte(v), &pts)
	}
	day := now.Format("2006-01-02")
	if n := len(pts); n > 0 && pts[n-1].Day == day {
		pts[n-1].Size = size
	} else {
		pts = append(pts, sizePoint{day, size})
	}
	if len(pts) > sizeHistoryDays {
		pts = pts[len(pts)-sizeHistoryDays:]
	}
	if b, err := json.Marshal(pts); err == nil {
		_ = e.st.SetKV(context.WithoutCancel(ctx), healthSizesKey, string(b))
	}
	from := pts[max(0, len(pts)-31)]
	then, err := time.ParseInLocation("2006-01-02", from.Day, now.Location())
	if err != nil {
		return 0, 0
	}
	return size - from.Size, int(now.Sub(then).Hours() / 24)
}

// backupAlert warns about the backups here that failed their last test, or
// clears the warning once none did: a bad one was replaced, or passed since.
func (e *Engine) backupAlert(ctx context.Context) (failed, total int) {
	list := e.st.Backups(ctx)
	msg := ""
	for _, b := range list { // newest first
		if b.Check == nil || b.Check.OK {
			continue
		}
		if failed++; failed == 1 {
			why := strings.TrimRight(strings.Join(strings.Fields(b.Check.Problem), " "), ".")
			msg = "The backup from " + time.Unix(b.Made, 0).Format("Jan 2, 15:04") + " failed its test: " + cut(why, 200) + ". See Health."
		}
	}
	if failed > 1 {
		msg = Tidy(fmt.Sprintf("%d of your %d backups failed the test. See Health for which, and why.", failed, len(list)))
	}
	e.setAlert(ctx, "verify", msg)
	return failed, len(list)
}

// VerifyBackups opens every backup now and records what it finds.
func (e *Engine) VerifyBackups(ctx context.Context, report func(string)) error {
	list := e.st.Backups(ctx)
	for i, b := range list {
		report(fmt.Sprintf("testing %d of %d: %s", i+1, len(list), filepath.Base(b.Name)))
		e.st.VerifyBackup(ctx, b.Path)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if failed, total := e.backupAlert(ctx); failed > 0 {
		return errors.New(Tidy(fmt.Sprintf("%d of %d backups failed", failed, total)))
	}
	report(fmt.Sprintf("%d backups passed", len(list)))
	return nil
}
