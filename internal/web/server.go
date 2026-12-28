// Package web serves the UI, the JSON API and the Plex webhook endpoint.
package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
	"github.com/DrSeussFreak/BackTrackarr/internal/throttle"
)

//go:embed templates/*.html static/*
var assets embed.FS

type M = map[string]any

type authState struct {
	Code    *sinks.DeviceCode
	Err     string
	Done    bool
	Expires time.Time
}

type Server struct {
	cfg  *config.Config
	st   *store.Store
	eng  *core.Engine
	log  *slog.Logger
	tmpl map[string]*template.Template

	mu   sync.Mutex
	auth map[string]*authState

	signin *authState2 // sign-in: limiter, passkey ceremonies

	// Restart reloads the app with newly saved settings. Set by main.
	Restart     func()
	setup       setupState
	plexMgr     plexManager
	boot        string // changes each time the app reloads
	restartOnce sync.Once
	// Throttle paces outbound requests. Set by main, nil in tests.
	Throttle *throttle.Transport
	uploads  uploads
	autosave autosaveState

	perms    permCache // what each person may do
	adminMux *routeMux // every route behind sign-in
}

var funcs = template.FuncMap{
	"ts": func(unix int64) string {
		if unix < 365*86400 { // none, or a service's stand-in for "never", such as Steam's January 2, 1970
			return "—"
		}
		return time.Unix(unix, 0).Local().Format("2006-01-02 15:04")
	},
	"s":       func(n any) string { return pluralS(n) },
	"jobtime": func(t time.Time) string { return jobTime(t, time.Now()) },
	"builton": func(unix int64) string { return time.Unix(unix, 0).Local().Format("2006-01-02") },
	"hours": func(sec int64) string {
		h := sec / 3600
		if h >= 48 {
			return fmt.Sprintf("%s h (%s days)", num(h), num(h/24))
		}
		return fmt.Sprintf("%d h", h)
	},
	"everydur":    everyDur,
	"num":         num,
	"person":      personName,
	"aiName":      core.AIName,
	"people":      peopleNames,
	"appname":     config.AppName,
	"choicelabel": config.ChoiceLabel,
	"hm": func(sec int64) string {
		if sec <= 0 {
			return ""
		}
		if sec < 3600 {
			return fmt.Sprintf("%d m", max(sec/60, 1))
		}
		return fmt.Sprintf("%s h %d m", num(sec/3600), sec%3600/60)
	},
	"percent": func(f float64) string {
		if f <= 0 {
			return ""
		}
		return fmt.Sprintf("%.0f%%", f*100)
	},
	"pct": func(a, b int64) int64 {
		if b == 0 {
			return 0
		}
		return a * 100 / b
	},
	"display":   func(m model.Media) string { return m.Display() },
	"list":      func(v ...string) []string { return v },
	"i64":       func(n int) int64 { return int64(n) },
	"inc":       func(n int) int { return n + 1 },
	"mine":      func(string) bool { return false }, // replaced per server in New
	"badges":    func([]string) badgeSet { return badgeSet{} },
	"watchlink": func(string, string) string { return "" },
	"score":     func(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) },
	"votes": func(n int) string {
		switch {
		case n >= 1_000_000:
			return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M votes"
		case n >= 10_000:
			return strconv.Itoa(n/1000) + "k votes"
		case n == 1:
			return "1 vote"
		}
		return num(int64(n)) + " votes"
	},
	"titlelinks": titleLinks,
	"findurl":    findURL,
	"ratedfrom":  ratedFrom,
	"showurl":    showURL,
	"kindurl":    kindURL,
	"rankurl":    rankURL,
	"day":        dayText,
	"datestr":    dateText,
	"soonwhen":   soonWhen,
	"hourList": func() []int {
		out := make([]int, 24)
		for i := range out {
			out[i] = i
		}
		return out
	},
	"hourText": func(h int) string { return time.Date(2000, 1, 1, h, 0, 0, 0, time.UTC).Format("3 pm") },
	"inlist": func(v string, list []string) bool {
		for _, x := range list {
			if strings.EqualFold(x, v) {
				return true
			}
		}
		return false
	},
	"past":     func(unix int64) bool { return unix < time.Now().Unix() },
	"imdbfind": func(title string) string { return "https://www.imdb.com/find/?s=tt&q=" + url.QueryEscape(title) },
}

func num(n int64) string {
	s := strconv.FormatInt(n, 10)
	if n < 0 {
		return s
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

func New(cfg *config.Config, st *store.Store, eng *core.Engine, log *slog.Logger) *Server {
	s := &Server{cfg: cfg, st: st, eng: eng, log: log, tmpl: map[string]*template.Template{}, auth: map[string]*authState{}, signin: newAuthState(), setup: setupState{pins: map[int64]*plexSignin{}}, boot: strconv.FormatInt(time.Now().UnixNano(), 36)}
	s.loadZone()
	eng.OnPlexRating(s.tellFrontarrRated)
	fm := template.FuncMap{}
	for k, v := range funcs {
		fm[k] = v
	}
	fm["mine"] = eng.IsMyService
	fm["badges"] = s.splitBadges
	fm["watchlink"] = s.watchLink
	fm["asset"] = assetURL
	fm["poster"] = s.posterURL
	fm["rowposter"] = s.rowPoster
	fm["onwatchlist"] = func(kind, title string, year int) bool {
		return s.watchingFor(context.Background(), kind, title, year) != 0
	}
	for _, page := range []string{"dashboard", "history", "sync", "library", "list", "restore", "comics", "recs", "streaming", "settings", "setup", "import", "autodelete", "shelf", "login", "mfa", "security", "encryption", "jobs", "connections", "health", "show", "title", "mark", "unmark", "ratingsfill", "item", "notifications", "watchlist", "calendar", "year", "search", "dangerous", "appearance", "frontarr", "accounts", "requests", "join", "noaccess", "notices", "notice", "noticekinds", "downloads", "updates"} {
		s.tmpl[page] = template.Must(template.New("").Funcs(fm).ParseFS(assets, "templates/layout.html", "templates/"+page+".html"))
	}
	return s
}

func (s *Server) Handler() http.Handler {
	root := http.NewServeMux()
	root.HandleFunc("POST /webhook/plex/{token}", s.plexWebhook)
	root.HandleFunc("POST /webhook/arr/{instance}/{token}", s.arrWebhook)
	root.HandleFunc("POST /webhook/app/{name}/{token}", s.appWebhook)
	root.HandleFunc("POST /pair/frontarr", s.pairAskIn)
	root.HandleFunc("GET /pair/frontarr/{id}", s.pairCheck)
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.st.DB.PingContext(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("X-Backtrackarr-Boot", s.boot)
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, "ok")
	})

	admin := newRouteMux()
	s.adminMux = admin
	admin.HandleFunc("GET /{$}", s.dashboard)
	admin.HandleFunc("POST /home/layout", s.homeSave)
	admin.HandleFunc("POST /home/layout/reset", s.homeReset)
	s.routesAppActions(admin)
	admin.HandleFunc("POST /import/everything", s.importEverything)
	admin.HandleFunc("POST /upload/chunk", s.uploadChunk)
	s.routesJobs(admin)
	s.routesConnections(admin)
	admin.HandleFunc("GET /history", s.history)
	admin.HandleFunc("POST /plays/{id}/delete", s.deletePlay)
	admin.HandleFunc("GET /sync", s.syncPage)
	admin.HandleFunc("POST /sync/{name}/connect", s.connect)
	admin.HandleFunc("POST /sync/{name}/disconnect", s.disconnect)
	admin.HandleFunc("GET /sync/{name}/callback", s.syncCallback)
	admin.HandleFunc("POST /sync/{name}/push", s.push)
	admin.HandleFunc("POST /sync/{name}/retry", s.retry)
	admin.HandleFunc("POST /import/plex", s.importPlex)
	admin.HandleFunc("POST /import/trakt", s.importTrakt)
	admin.HandleFunc("POST /backup", s.backup)
	admin.HandleFunc("GET /api/stats", s.apiStats)
	admin.HandleFunc("GET /api/upnext", s.apiUpNext)
	admin.HandleFunc("GET /api/history", s.apiHistory)
	admin.HandleFunc("GET /api/export", s.apiExport)
	s.routesExtra(admin)
	s.routesStreaming(root, admin)
	root.Handle("GET /static/", staticFiles())
	s.routesAuth(root)
	s.routesSecurity(admin)
	s.routesSettings(admin)
	s.routesShelf(admin)
	s.routesSetup(admin)
	s.routesImport(root, admin)
	s.routesAutoDelete(admin)
	s.routesHealth(admin)
	s.routesDangerous(admin)
	s.routesTitles(admin)
	s.routesAppAPI(admin)
	s.routesRatings(admin)
	s.routesWatching(root, admin)
	s.routesTheme(root, admin)
	s.routesAccounts(root, admin)
	s.routesCenterAPI(admin)
	s.routesExploreAPI(admin)
	s.routesAudiobookshelfAPI(admin)
	s.routesOffline(admin)
	s.routesReports(admin)
	root.Handle("/", s.guard(s.gate(admin, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.learnZone(r)
		admin.ServeHTTP(asPageJSON(withThemeUser(w, r), r), r)
	}))))
	return withNoCSS(root) // ?nocss=1 on any page: no theme or custom CSS
}

func (s *Server) render(w http.ResponseWriter, page string, data M) {
	p := s.permsFor(context.Background(), themeUserOf(w))
	s.limitToOwn(p, data)
	data["Can"] = p.canMap()
	data["MeName"] = p.shown
	if pj, app := w.(pageJSONWriter); app {
		if _, has := pageFields[page]; (pj.blocks || !has) && page != "login" && page != "mfa" {
			s.renderBlocks(w, page, data)
			return
		}
		t, _, _ := s.themeFor(context.Background(), themeUserOf(w))
		data["Hidden"] = hiddenList(s.withDenied(context.Background(), themeUserOf(w), hideSet(t.Hidden))) // the apps hide the same sections
		renderPageJSON(w, page, data)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if deny := s.denyRules(p, s.adminMux); len(deny) > 0 {
		data["Deny"] = deny
	}
	if _, bare := data["Bare"]; !bare && page != "login" && page != "mfa" && p.can("health") {
		data["Alerts"] = s.eng.Alerts(context.Background())
	}
	if _, bare := data["Bare"]; !bare && page != "login" && page != "mfa" && p.can("notifications") {
		data["Bell"] = s.unreadNotices(context.Background(), p)
	}
	setDisplayNames(s.eng.DisplayNames(context.Background())) // one small settings read: names change rarely, pages must agree
	s.themeLayout(w, data)
	if err := s.tmpl[page].ExecuteTemplate(w, "layout", data); err != nil {
		s.log.Error("render", "page", page, "err", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	s.log.Error("request", "err", err)
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func back(w http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ---------- webhook ----------

func (s *Server) plexWebhook(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.PathValue("token")), []byte(s.cfg.WebhookToken)) != 1 {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	var raw []byte
	if mr, err := r.MultipartReader(); err == nil {
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				http.Error(w, "bad multipart body", http.StatusBadRequest)
				return
			}
			if part.FormName() == "payload" {
				raw, _ = io.ReadAll(io.LimitReader(part, 1<<20))
			}
			part.Close() // skips the thumbnail without buffering it
		}
	} else {
		raw, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20)) // plain JSON (handy for testing)
	}
	if len(raw) == 0 {
		http.Error(w, "missing payload", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.eng.HandlePlexWebhook(ctx, raw); err != nil {
		s.log.Error("plex webhook", "err", err)
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- pages ----------

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	user := r.URL.Query().Get("user")
	tm := newSteps()
	stats, updating := s.st.StatsSeenBy(r.Context(), user, permsOf(r).hiddenLibList())
	stats = s.libFilterOf(r).stats(stats)
	tm.mark("stats")
	recent, err := s.st.History(r.Context(), store.HistoryQuery{User: user, Limit: 15, Hidden: permsOf(r).hiddenLibList()})
	if err != nil {
		s.fail(w, err)
		return
	}
	tm.mark("recent")
	users, _ := s.visibleUsers(r.Context())
	tm.mark("users")
	// What to watch next is one person's: with "All users" it is the main person's.
	nextFor := user
	if nextFor == "" {
		nextFor = s.defaultUser(users)
	}
	next, err := s.eng.UpNextNow(r.Context(), nextFor, homeWait) // a first-ever list is worked out behind the page
	if err != nil {
		s.log.Warn("continue watching", "err", err)
		next = nil
	}
	next = s.libFilterOf(r).upNext(next)
	tm.mark("next")
	hide := s.hidden(r)
	home := visibleHome(s.homeLayout(r.Context(), s.homeOwner(r)), hide) // hidden sections' cards leave Home
	data := M{"Title": "Home", "Nav": "dash", "CanSearchAll": s.eng.CanSearch("show") || s.eng.CanSearch("movie"), "Next": next, "NextFor": nextFor, "Stats": stats, "StatsUpdating": updating, "Recent": recent, "Users": users, "User": user,
		"NeedsSetup": s.cfg.PlexURL == "" || s.cfg.PlexToken == "", "Home": home, "HomeOwn": s.homeOwner(r) != "",
		"PlexNeedsSignIn": s.plexStatus().State == plexStateSignIn}
	tm.mark("layout")
	data["Activity"] = s.activity(r.Context(), user, permsOf(r).hiddenLibList())
	tm.mark("activity")
	data["Checkins"], _ = s.st.OpenCheckins(r.Context(), "")
	// Books and games cover one account each, so they aren't split by Plex user.
	if user == "" {
		var booksUpdating, gamesUpdating bool
		if !hide["books"] {
			var b *store.ShelfStats
			b, booksUpdating = s.st.ShelfStatsNow(r.Context(), "")
			if b != nil && b.Titles > 0 {
				data["Books"] = b
			}
		}
		if !hide["games"] {
			var g *store.ShelfStats
			g, gamesUpdating = s.st.ShelfStatsNow(r.Context(), "game")
			if g != nil && g.Titles > 0 {
				data["Games"] = g
			}
		}
		data["StatsUpdating"] = updating || booksUpdating || gamesUpdating
		recentType := "all" // books and games, less whichever is hidden
		if hide["books"] {
			recentType = "game"
		} else if hide["games"] {
			recentType = "" // books and audiobooks
		}
		if !hide["books"] || !hide["games"] {
			data["ShelfRecent"], _ = s.st.RecentShelfEvents(r.Context(), recentType, 10)
		}
	}
	tm.mark("shelf")
	data["Cards"], data["CardsPending"] = s.homeCards(r.Context(), home, user, nextFor, tm) // only the cards on this Home
	tm.header(w)
	s.render(w, "dashboard", data)
	tm.logIfSlow(s.log, "home")
}

func parseCursor(v string) (int64, int64) {
	a, b, ok := strings.Cut(v, "_")
	if !ok {
		return 0, 0
	}
	ts, _ := strconv.ParseInt(a, 10, 64)
	id, _ := strconv.ParseInt(b, 10, 64)
	return ts, id
}

func historyQuery(r *http.Request) store.HistoryQuery {
	q := r.URL.Query()
	hq := store.HistoryQuery{User: q.Get("user"), Kind: q.Get("kind"), Search: strings.TrimSpace(q.Get("q")), Hidden: permsOf(r).hiddenLibList()}
	hq.BeforeTS, hq.BeforeID = parseCursor(q.Get("before"))
	hq.Limit, _ = strconv.Atoi(q.Get("limit"))
	if hq.Limit <= 0 {
		hq.Limit = 50
	}
	return hq
}

func nextCursor(rows []store.PlayRow, limit int) string {
	if len(rows) < limit || len(rows) == 0 {
		return ""
	}
	last := rows[len(rows)-1]
	return fmt.Sprintf("%d_%d", last.WatchedAt, last.ID)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hq := historyQuery(r)
	total, err := s.st.HistoryCount(ctx, hq)
	if err != nil {
		s.fail(w, err)
		return
	}
	pages := max((total+hq.Limit-1)/hq.Limit, 1)
	cursor := func(page int) string { // the address part that opens a page
		if page <= 1 {
			return ""
		}
		ts, id, err := s.st.HistoryCursorAt(ctx, hq, (page-1)*hq.Limit)
		if err != nil {
			return ""
		}
		return fmt.Sprintf("%d_%d", ts, id)
	}
	// ?page=N jumps to a page: it becomes the cursor that opens it.
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p >= 1 {
		p = min(p, pages)
		hq.BeforeTS, hq.BeforeID = parseCursor(cursor(p))
	}
	rows, err := s.st.History(ctx, hq)
	if err != nil {
		s.fail(w, err)
		return
	}
	newer, _ := s.st.HistoryNewer(ctx, hq)
	page := newer/hq.Limit + 1
	link := func(before string) string {
		v := url.Values{}
		for k, val := range map[string]string{"q": hq.Search, "kind": hq.Kind, "user": hq.User, "before": before} {
			if val != "" {
				v.Set(k, val)
			}
		}
		return "?" + v.Encode()
	}
	users, _ := s.visibleUsers(ctx)
	data := M{"Title": "History", "Nav": "history", "Rows": rows, "Q": hq, "Users": users,
		"Next": nextCursor(rows, hq.Limit), "Page": int64(page), "Pages": int64(pages), "Total": int64(total), "First": link("")}
	// Previous and Last are worked out only when followed (?page=N): finding
	// where a deep page starts costs a walk through the plays before it, and
	// doing that on every load made History slow on a long history.
	pageLink := func(n int) string {
		if n <= 1 {
			return link("")
		}
		v := url.Values{"page": {strconv.Itoa(n)}}
		for k, val := range map[string]string{"q": hq.Search, "kind": hq.Kind, "user": hq.User} {
			if val != "" {
				v.Set(k, val)
			}
		}
		return "?" + v.Encode()
	}
	if page > 1 {
		data["PrevURL"] = pageLink(page - 1)
	}
	if n := nextCursor(rows, hq.Limit); n != "" {
		data["NextURL"] = link(n)
	}
	if page < pages {
		data["LastURL"] = pageLink(pages)
	}
	s.render(w, "history", data)
}

func (s *Server) deletePlay(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	_, services, err := s.eng.RemovePlays(r.Context(), []int64{id})
	if err != nil {
		s.fail(w, err)
		return
	}
	msg := "Removed the play from history. Imports won't add it back."
	if len(services) > 0 {
		msg += " Also removing it from " + strings.Join(services, ", ") + "."
	}
	to := "/history"
	if ref, err := url.Parse(r.Header.Get("Referer")); err == nil && ref.Path != "" {
		to = safeBack(ref.RequestURI())
	}
	s.flash(w, r, to, msg)
}

type sinkRow struct {
	Name, Label, Kind string
	Ready             bool
	CanAuth           bool
	Problem           string
	Stats             *store.SinkStats
	Auth              *authState
}

func (s *Server) syncPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tm := newSteps()
	stats, err := s.st.OutboxStats(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	tm.mark("queue")
	var rows []sinkRow
	configured := map[string]bool{}
	pending := false
	for _, sk := range s.eng.Sinks() {
		configured[sk.Kind()] = true
		_, canAuth := sk.(sinks.Authorizer)
		st := stats[sk.Name()]
		if st == nil {
			st = &store.SinkStats{}
		}
		s.mu.Lock()
		a := s.auth[sk.Name()]
		if a != nil {
			snapshot := *a // the poller goroutine mutates the original
			a = &snapshot
		}
		s.mu.Unlock()
		if a != nil && !a.Done && a.Err == "" {
			pending = true
		}
		problem := ""
		if t, ok := sk.(sinks.Troubled); ok {
			problem = t.Problem()
		}
		if problem != "" {
			st.LastError = "" // an old error can quote the bad value
		}
		rows = append(rows, sinkRow{Name: sk.Name(), Label: sk.Label(), Kind: sk.Kind(), Ready: sk.Ready(ctx), CanAuth: canAuth, Problem: problem, Stats: st, Auth: a})
	}
	var missing []string
	for _, k := range [][2]string{{"floppy", "Floppy"}, {"relay", "Plex webhook relay"}, {"simkl", "Simkl"}, {"trakt", "Trakt"}} {
		if !configured[k[0]] {
			missing = append(missing, k[1])
		}
	}
	users, _ := s.visibleUsers(ctx)
	base := s.privateURL(r)
	jobs := s.eng.Jobs.List()
	tm.mark("services")
	tm.header(w)
	s.render(w, "sync", M{"Title": "Sync", "Nav": "sync", "Sinks": rows, "Missing": missing, "Users": users,
		"DefaultUser": s.defaultUser(users), "Jobs": jobs, "HasPlex": s.eng.HasPlex(),
		"WebhookURL": base + "/webhook/plex/" + s.cfg.WebhookToken,
		"RatingSync": s.eng.LastRatingSync(ctx), "Flash": takeFlash(w, r),
		"Refresh": pending || s.eng.Jobs.AnyRunning(), "Cfg": s.cfg})
}

func (s *Server) defaultUser(users []store.NameCount) string {
	if len(s.cfg.ScrobbleUsers) > 0 {
		return s.cfg.ScrobbleUsers[0]
	}
	if len(users) > 0 {
		return users[0].Name
	}
	return ""
}

func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	a, ok := s.eng.Sink(name).(sinks.Authorizer)
	if !ok {
		http.NotFound(w, r)
		return
	}
	dc, err := a.StartAuth(r.Context())
	st := &authState{Code: dc}
	if err != nil {
		st.Err = err.Error()
	} else {
		st.Expires = time.Now().Add(time.Duration(dc.ExpiresIn) * time.Second)
		go s.pollAuth(name, a, st)
	}
	s.mu.Lock()
	s.auth[name] = st
	s.mu.Unlock()
	back(w, r, "/sync")
}

func (s *Server) pollAuth(name string, a sinks.Authorizer, st *authState) {
	interval := time.Duration(max(st.Code.Interval, 5)) * time.Second
	ctx, cancel := context.WithDeadline(s.eng.Context(), st.Expires)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			st.Err = "code expired, try again"
			s.mu.Unlock()
			return
		case <-time.After(interval):
		}
		done, err := a.PollAuth(ctx, st.Code)
		s.mu.Lock()
		if err != nil {
			st.Err = err.Error()
		}
		st.Done = done
		s.mu.Unlock()
		if done || err != nil {
			s.log.Info("authorization finished", "sink", name, "ok", done, "err", err)
			return
		}
	}
}

func (s *Server) disconnect(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	a, ok := s.eng.Sink(name).(sinks.Authorizer)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := a.Disconnect(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	s.mu.Lock()
	delete(s.auth, name)
	s.mu.Unlock()
	back(w, r, "/sync")
}

func (s *Server) push(w http.ResponseWriter, r *http.Request) {
	name, user := r.PathValue("name"), r.FormValue("user")
	if s.eng.Sink(name) == nil || user == "" {
		http.Error(w, "unknown service or missing user", http.StatusBadRequest)
		return
	}
	s.eng.Jobs.Start(s.eng.Context(), "push → "+name, func(ctx context.Context, report func(string)) error {
		return s.eng.PushHistory(ctx, name, user, report)
	})
	done(w, r, "/sync", "Sending "+personName(user)+"'s history to "+name+". It runs in the background.")
}

func (s *Server) retry(w http.ResponseWriter, r *http.Request) {
	if _, err := s.st.RetryFailed(r.Context(), r.PathValue("name")); err != nil {
		s.fail(w, err)
		return
	}
	s.eng.Wake()
	done(w, r, "/sync", "Trying the failed items for "+r.PathValue("name")+" again.")
}

func (s *Server) importPlex(w http.ResponseWriter, r *http.Request) {
	if _, err := s.eng.StartPlexImport(); err != nil {
		s.flash(w, r, "/sync", "Couldn't start the import: "+err.Error())
		return
	}
	done(w, r, "/sync", "Importing from Plex. It runs in the background.")
}

func (s *Server) importTrakt(w http.ResponseWriter, r *http.Request) {
	user := strings.TrimSpace(r.FormValue("user"))
	if user == "" {
		http.Error(w, "missing user", http.StatusBadRequest)
		return
	}
	if _, err := s.eng.StartTraktImport(user); err != nil {
		s.flash(w, r, "/sync", "Couldn't start the import: "+err.Error())
		return
	}
	done(w, r, "/sync", "Importing "+personName(user)+"'s Trakt history. It runs in the background.")
}

func (s *Server) backup(w http.ResponseWriter, r *http.Request) {
	s.eng.Jobs.Start(s.eng.Context(), "backup", func(ctx context.Context, report func(string)) error {
		return s.eng.BackupNow(ctx, report)
	})
	to := "/sync"
	if u, err := url.Parse(r.Referer()); err == nil && (u.Path == "/encryption" || u.Path == "/health") {
		to = u.Path // stay where the button was
	}
	back(w, r, to)
}

// ---------- JSON API ----------

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// apiUpNext is the Continue watching list as JSON, for widgets and scripts:
// next episodes, sequels and prequels, and what is coming soon. Without
// ?user= it answers for the main person.
func (s *Server) apiUpNext(w http.ResponseWriter, r *http.Request) {
	user := r.URL.Query().Get("user")
	if user == "" {
		users, _ := s.visibleUsers(r.Context())
		user = s.defaultUser(users)
	}
	next, err := s.eng.UpNext(r.Context(), user)
	next = s.libFilterOf(r).upNext(next)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, next)
}

// apiStats answers at once, like the dashboard: the last totals worked out,
// refreshed in the background when plays have come in since. Working them
// out on a big history can take a minute, far too long for an app to wait.
// X-Stats-Updating says newer totals are on the way.
func (s *Server) apiStats(w http.ResponseWriter, r *http.Request) {
	st, updating := s.st.StatsSeenBy(r.Context(), r.URL.Query().Get("user"), permsOf(r).hiddenLibList())
	st = s.libFilterOf(r).stats(st)
	if updating {
		w.Header().Set("X-Stats-Updating", "1")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, st)
}

func (s *Server) apiHistory(w http.ResponseWriter, r *http.Request) {
	hq := historyQuery(r)
	rows, err := s.st.History(r.Context(), hq)
	if err != nil {
		s.fail(w, err)
		return
	}
	if rows == nil {
		rows = []store.PlayRow{}
	}
	writeJSON(w, M{"items": rows, "next": nextCursor(rows, hq.Limit)})
}

// apiExport streams every play as newline-delimited JSON.
func (s *Server) apiExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="backtrackarr-export-`+time.Now().Format("20060102")+`.ndjson"`)
	enc := json.NewEncoder(w)
	lf := s.libFilterOf(r)
	if err := s.st.ExportPlays(r.Context(), func(p store.PlayRow) error {
		if lf.play(p.Media) {
			return nil
		}
		return enc.Encode(p)
	}); err != nil {
		s.log.Error("export", "err", err)
	}
}

// jobTime is a job's last change: the time today, with the date before that.
func jobTime(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Format("2006-01-02") == now.Format("2006-01-02") {
		return t.Format("15:04:05")
	}
	return t.Format("Jan 2, 15:04")
}

// pluralS is the s after a count in a page: play{{s .N}}.
func pluralS(n any) string {
	if fmt.Sprint(n) == "1" {
		return ""
	}
	return "s"
}
