// BackTrackarr: a self-hosted watch history that scrobbles from Plex
// and forwards to Trakt, Simkl, Floppy and anything that accepts Plex webhooks.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	_ "time/tzdata" // correct local times in minimal containers

	"github.com/DrSeussFreak/BackTrackarr/internal/auth"
	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
	"github.com/DrSeussFreak/BackTrackarr/internal/throttle"
	"github.com/DrSeussFreak/BackTrackarr/internal/web"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(model.Version)
		return
	}
	cfg := config.Load()
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(cfg))
	}
	if err := dropRoot(); err != nil {
		fmt.Fprintln(os.Stderr, "BackTrackarr:", err)
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "restore" {
		os.Exit(restoreBackup(cfg, os.Args[2:]))
	}
	// Saving on the Settings page ends run, and the loop starts it again with
	// the new values, without restarting the process or container.
	for {
		again, err := run()
		if err != nil {
			slog.New(slog.NewTextHandler(os.Stdout, nil)).Error("fatal", "err", err)
			os.Exit(1)
		}
		if !again {
			return
		}
	}
}

// run serves until shutdown. It returns true if settings changed and the app
// should start again.
func run() (bool, error) {
	cfg := config.Load() // the data folder always comes from the environment
	useDataTemp(cfg.DataDir)
	enc, err := store.PrepareEncryption(cfg.DataDir, cfg.EncryptionKeyFile)
	if err != nil {
		return false, err
	}
	st, err := store.OpenWith(cfg.DataDir, enc)
	if err != nil {
		return false, err
	}
	saved, err := st.Settings(context.Background())
	if err != nil {
		st.Close()
		return false, err
	}
	moved := 0
	if !config.IgnoreSaved() {
		if moved, err = moveEnvToApp(st, cfg, saved); err != nil {
			st.Close()
			return false, err
		}
	}
	passwordHash := saved[config.AdminPasswordKey]
	if config.IgnoreSaved() {
		saved = nil
		if cfg.AdminPassword != "" {
			passwordHash = "" // recovery: the environment's password applies
		}
	}
	config.SetOverrides(saved)
	cfg = config.Load()
	if passwordHash != "" {
		cfg.AdminPassword = passwordHash
	}
	if cfg.TimeZone != "" {
		if loc, err := time.LoadLocation(cfg.TimeZone); err == nil {
			time.Local = loc
		}
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	if config.IgnoreSaved() {
		log.Warn("SETTINGS_IGNORE: using environment variables only; saved settings are kept but not applied")
	}
	if moved > 0 {
		log.Info("moved settings from the environment into the app; they can be removed from the stack", "values", moved)
	}
	st.CompressBackups = cfg.BackupCompress
	if n := st.CleanLeftovers(); n > 0 {
		log.Info("removed files left by an interrupted backup", "count", n)
	}
	if cfg.AuthReset {
		if err := st.ResetMFA(context.Background(), cfg.AdminUser); err != nil {
			st.Close()
			return false, err
		}
		log.Warn("AUTH_RESET: removed MFA, passkeys and sessions; sign in with the password, then remove AUTH_RESET", "user", cfg.AdminUser)
	}
	defer st.Close()

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(sigCtx)
	defer cancel()
	var restart atomic.Bool

	if cfg.WebhookToken == "" {
		if cfg.WebhookToken, err = st.EnsureSecret(ctx, "webhook_token"); err != nil {
			return false, err
		}
	}
	var px *plex.Client
	if cfg.PlexURL != "" && cfg.PlexToken != "" {
		px = plex.NewClient(cfg.PlexURL, cfg.PlexToken)
		px.AllowWrites = cfg.PlexAllowWrites
		px.PlexTV = cfg.PlexTVURL
	}
	limiter := setupThrottle(cfg, st)
	all := sinks.Build(cfg, st)
	if !config.IgnoreSaved() { // in recovery, saved addresses only look removed
		names := make([]string, 0, len(all))
		for _, sk := range all {
			names = append(names, sk.Name())
		}
		if err := st.DropOrphanSends(ctx, names); err != nil {
			log.Warn("couldn't clear sends for removed webhooks", "err", err)
		}
	}
	eng := core.New(ctx, cfg, st, px, all, log)
	// Runs before the database closes: jobs stop at a safe point and continue
	// on the next start.
	defer func() {
		cancel()
		eng.Jobs.Wait(8 * time.Second)
	}()
	if err := eng.ResumeJobs(ctx); err != nil {
		log.Warn("couldn't load saved jobs", "err", err)
	}

	ui := web.New(cfg, st, eng, log)

	// About twenty loops start here, and most read the database first thing.
	// Started all at once they queued for its connections, and the first
	// pages after a restart waited behind them. What live playback needs
	// starts now; the rest follow one at a time, a moment apart.
	later := stagger(ctx, 750*time.Millisecond)
	// The heavy ones (Plex archive, backups, health check, imports, ...) do a
	// full pass the moment they start. Together they kept the database busy
	// for the first minute or two after a restart, so pages and the startup
	// warm-up waited 5-20 s. They now wait until the warm-up is done and go
	// one at a time, half a minute apart. Their regular schedules don't change.
	heavy := staggerFrom(ctx, 2*time.Minute, 30*time.Second)
	go eng.RunWorker(ctx)
	if px != nil && cfg.PlexPoll > 0 {
		go eng.RunPoller(ctx, cfg.PlexPoll)
	}
	if px != nil {
		go eng.RunNowPlaying(ctx)
		go eng.RunPlexRatings(ctx) // ratings given here that Plex hasn't taken yet
		go eng.RunUpgrades(ctx)
		if cfg.PlexArchiveEvery > 0 {
			go eng.RunPlexLive(ctx) // copies what changes in Plex as it changes
		}
	}
	heavy(func() { eng.RunAppUpdates(ctx) }) // does nothing until Portainer is connected
	later(func() { st.KeepNames(ctx) })      // search looks through these
	later(func() { st.StatsNow(ctx, "") })   // have home page totals ready after a restart
	if px != nil && cfg.PlexArchiveEvery > 0 {
		heavy(func() { eng.RunArchiver(ctx) })
	}
	if px != nil {
		heavy(func() { eng.RunRatingSync(ctx) })
	}
	if px != nil {
		heavy(func() { eng.RunPlexWatchlistPush(ctx) }) // returns at once unless writes and the setting are on
		heavy(func() { eng.RunPlexWatchlistPull(ctx) }) // only reads Plex
	}
	if px != nil && cfg.PlexWatchScan > 0 {
		heavy(func() { eng.RunWatchScan(ctx) })
	}
	if cfg.BackupKeep > 0 {
		heavy(func() { eng.RunBackups(ctx) })
	}
	heavy(func() { st.KeepYear(ctx) })      // Year in review opens without a wait
	heavy(func() { st.KeepShowLists(ctx) }) // long shows open quickly from these
	heavy(func() { eng.RunHealth(ctx) })
	later(func() { eng.RunCheckIns(ctx) })    // records check-ins whose running time has passed
	later(func() { eng.RunWatchStatus(ctx) }) // takes down "watching now" in Discord when Frontarr goes quiet
	later(func() { eng.RunCLZWatcher(ctx) })
	later(func() { eng.RunStreamWatcher(ctx) })
	later(func() { eng.RunShelfWatcher(ctx) })
	if len(eng.HistorySources(ctx)) > 0 {
		heavy(func() { eng.RunHistorySources(ctx) })
	}
	later(func() { eng.RunNotifications(ctx) }) // the daily digest; other notifications go out as things happen
	if len(cfg.Arr) > 0 {
		later(func() { eng.RunAutoDelete(ctx) }) // does nothing until the master switch is on
	}
	if cfg.Shelf.SyncEvery > 0 && eng.HasShelfSources(ctx) {
		heavy(func() { eng.RunShelfSync(ctx) })
	}
	if cfg.TrackerPull > 0 && (cfg.TraktClientID != "" || cfg.SimklClientID != "") {
		heavy(func() { eng.RunTrackerPull(ctx) })
	}
	if len(cfg.Arr) > 0 && cfg.ArrArchiveEvery > 0 {
		heavy(func() { eng.RunArrArchiver(ctx) })
		heavy(func() { eng.RunArrSync(ctx) }) // titles added, changed or removed since
	}
	heavy(func() { eng.RunAIModels(ctx) })   // keeps the model dropdowns current
	heavy(func() { eng.RunRecRefresh(ctx) }) // does nothing without an AI key or a first request
	// Nameless copies of named watches, from before managed users had names
	// in scans. It deletes, so it holds the write lock: it goes last.
	heavy(func() {
		if n, err := st.DropNamelessDuplicates(ctx); err == nil && n > 0 {
			log.Info("removed plays recorded twice, once without a name", "plays", n)
		}
	})
	st.WarmShelfStats()

	go ui.Warm(ctx) // work out the slow answers now, so the first page after a restart doesn't wait for them
	ui.Throttle = limiter
	ui.Restart = func() {
		restart.Store(true)
		cancel()
	}
	go ui.RunPlexManager(ctx)
	go ui.KeepFrontarrCurrent(ctx) // find Frontarr again when it moves
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           ui.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		sctx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		srv.Shutdown(sctx)
	}()

	names := make([]string, 0, len(all))
	for _, s := range all {
		names = append(names, s.Name())
	}
	if cfg.AdminPassword == "" {
		log.Warn("no password is set; the web UI is open to anyone who can reach it. Set one on the Settings page")
	}
	if cfg.EnvFile != "" {
		log.Info("settings file loaded", "file", cfg.EnvFile)
	}
	log.Info("backtrackarr started", "version", model.Version, "listen", cfg.Listen, "data", cfg.DataDir,
		"services", strings.Join(names, ","), "plex_server", px != nil, "plex_writes", cfg.PlexAllowWrites)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return false, err
	}
	<-stopped
	return restart.Load() && sigCtx.Err() == nil, nil
}

// moveEnvToApp saves environment settings the app doesn't hold yet, with the
// password hashed, and adds them to saved. After one start, the stack needs
// no variables.
func moveEnvToApp(st *store.Store, cfg *config.Config, saved map[string]string) (int, error) {
	set := config.FromEnv(saved)
	p := cfg.AdminPassword
	if p != "" && saved[config.AdminPasswordKey] == "" && !(strings.HasPrefix(p, "<") && strings.HasSuffix(p, ">")) {
		if !auth.IsPasswordHash(p) {
			h, err := auth.HashPassword(p)
			if err != nil {
				return 0, err
			}
			p = h
		}
		set[config.AdminPasswordKey] = p
	}
	if len(set) == 0 {
		return 0, nil
	}
	if err := st.SaveSettings(context.Background(), set, nil); err != nil {
		return 0, err
	}
	for k, v := range set {
		saved[k] = v
	}
	return len(set), nil
}

// useDataTemp puts temp files (large uploads, big sorts, backups) on the data
// volume. The container image has no /tmp, and keeping them out of memory is
// what lets large imports fit the container's memory limit.
func useDataTemp(dataDir string) {
	dir := filepath.Join(dataDir, "tmp")
	_ = os.RemoveAll(dir) // only leftovers from an earlier run
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return
	}
	os.Setenv("TMPDIR", abs)
	os.Setenv("SQLITE_TMPDIR", abs)
}

// setupThrottle paces all outbound requests. Your own servers are exempt, and
// a service's back-off period is saved so a restart can't break it.
func setupThrottle(cfg *config.Config, st *store.Store) *throttle.Transport {
	t := throttle.Install()
	c := cfg.Shelf
	own := []string{cfg.PlexURL, cfg.FloppyURL, cfg.SeerrURL, cfg.TautulliURL, cfg.CrossWatchURL, cfg.PlektURL, cfg.KodiURL, c.AudiobookshelfURL, c.KomgaURL, c.KavitaURL, c.RommURL}
	for _, a := range cfg.Arr {
		own = append(own, a.URL)
	}
	for _, m := range cfg.MediaServers {
		own = append(own, m.URL)
	}
	t.SetExempt(own)
	const key = "throttle|cooldowns"
	if v, err := st.GetKV(context.Background(), key); err == nil && v != "" {
		var saved map[string]int64
		if json.Unmarshal([]byte(v), &saved) == nil {
			t.Restore(saved)
		}
	}
	t.OnChange(func(m map[string]int64) {
		if b, err := json.Marshal(m); err == nil {
			_ = st.SetKV(context.Background(), key, string(b))
		}
	})
	return t
}

// restoreBackup puts an encrypted backup into an empty data folder.
func restoreBackup(cfg *config.Config, args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: backtrackarr restore /path/to/backup.7z (or an older .btbak)")
		return 2
	}
	useDataTemp(cfg.DataDir)
	if err := store.RestoreBackup(context.Background(), cfg.DataDir, args[0], cfg.EncryptionKeyFile, os.Getenv("RECOVERY_KEY")); err != nil {
		fmt.Fprintln(os.Stderr, "restore failed:", err)
		return 1
	}
	fmt.Println("restored. Start BackTrackarr with the same ENCRYPTION_KEY_FILE.")
	return 0
}

func healthcheck(cfg *config.Config) int {
	addr := cfg.Listen
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		return 1
	}
	resp.Body.Close()
	return 0
}

// stagger returns a function that starts each function it is given in its
// own goroutine, the first after gap and each next one gap after the one
// before. Nothing starts once ctx is done.
func stagger(ctx context.Context, gap time.Duration) func(func()) {
	return staggerFrom(ctx, gap, gap)
}

// staggerFrom starts each function given to it in its own goroutine: the
// first after first, each next one gap later.
func staggerFrom(ctx context.Context, first, gap time.Duration) func(func()) {
	var mu sync.Mutex
	n := 0
	return func(f func()) {
		mu.Lock()
		wait := first + time.Duration(n)*gap
		n++
		mu.Unlock()
		go func() {
			t := time.NewTimer(wait)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			f()
		}()
	}
}
