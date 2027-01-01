package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// steps times the parts of building a page. The result goes out as a
// Server-Timing header, which a browser's network tools show, so a slow page
// on a large library says which part was slow. It holds durations only.
type steps struct {
	start, last time.Time
	parts       []string
}

func newSteps() *steps { now := time.Now(); return &steps{start: now, last: now} }

// slowPage is how long a page may take before its steps are logged.
const slowPage = 5 * time.Second

// logIfSlow notes, after a page is sent, which of its steps were slow, so a
// slow page that can't be caught in the act still says why.
func (t *steps) logIfSlow(log interface{ Warn(string, ...any) }, page string) {
	t.mark("render")
	if took := time.Since(t.start); took >= slowPage {
		log.Warn("slow page", "page", page, "took", took.Round(time.Millisecond).String(), "steps", strings.Join(t.parts, ", "))
	}
}

// mark closes the step that just ran, under a short name.
func (t *steps) mark(name string) {
	now := time.Now()
	t.parts = append(t.parts, fmt.Sprintf("%s;dur=%d", name, now.Sub(t.last).Milliseconds()))
	t.last = now
}

func (t *steps) header(w http.ResponseWriter) {
	w.Header().Set("Server-Timing", strings.Join(t.parts, ", "))
}

// warmDelay is how long Warm lets startup work and the first requests go
// first.
var warmDelay = 10 * time.Second

// Warm works out, once at startup, the answers that take reading a long
// history: who has plays, where plays came from, and what the main person
// has watched. Then it builds every visible person's home page, one person
// at a time. Without it the first visitor after a restart, or the first
// visit to someone else's home page, waited many seconds for them.
func (s *Server) Warm(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(warmDelay):
	}
	s.nameLinkRequests(ctx)
	start := time.Now()
	users, _ := s.visibleUsers(ctx)
	_, _ = s.st.SourceCounts(ctx)
	main := s.defaultUser(users)
	if main != "" && ctx.Err() == nil {
		_, _ = s.st.SeenSetNow(ctx, main)
		_, _ = s.st.FollowedTitles(ctx, main) // the calendar's "yours" marks
	}
	_, _ = s.st.ImportExtraCounts(ctx)
	if ctx.Err() == nil {
		s.st.WarmReports(ctx)
	}
	for _, kind := range []string{"", "game", "book", "audiobook"} { // Books and Games totals, and Books by kind
		if ctx.Err() == nil {
			_, _ = s.st.ShelfStats(ctx, kind)
		}
	}
	if ctx.Err() == nil {
		_ = s.eng.DVRShows(ctx) // Auto-delete's recorded-shows list
	}
	s.log.Info("slow answers ready", "took", time.Since(start).Round(time.Millisecond).String())

	start = time.Now()
	order := homeWarmOrder(main, users)
	for _, u := range order {
		if ctx.Err() != nil {
			return
		}
		s.warmHome(ctx, u, main)
	}
	s.log.Info("home pages ready", "people", len(order), "took", time.Since(start).Round(time.Millisecond).String())
}

// homeWarmOrder is whose home pages Warm builds: everyone together (the
// plain home page) and the main person. Not every person: on a small
// container, building all 11 people's pages at startup used enough memory
// that the container was killed and restarted over and over (2026-12-09).
// Other people's pages answer at once with "working it out" and fill in
// behind the page instead.
func homeWarmOrder(main string, _ []store.NameCount) []string {
	out := []string{""}
	if main != "" {
		out = append(out, main)
	}
	return out
}

// warmHome works out one person's home page answers and builds the page,
// which also looks up its posters, and throws the page away. main is whose
// Continue watching the plain home page shows.
func (s *Server) warmHome(ctx context.Context, user, main string) {
	if err := s.st.WarmStats(ctx, user); err != nil && ctx.Err() == nil {
		s.log.Debug("warming totals", "user", user, "err", err)
	}
	nextFor := user // Continue watching on the plain home page is the main person's
	if nextFor == "" {
		nextFor = main
	}
	if nextFor != "" {
		_, _ = s.eng.UpNext(ctx, nextFor)
	}
	s.fillActivity(ctx, fmt.Sprintf("%p|%s", s.st, user), user, nil)
	if ctx.Err() != nil {
		return
	}
	target := "/"
	if user != "" {
		target = "/?user=" + url.QueryEscape(user)
	}
	r, err := http.NewRequestWithContext(withoutCards(ctx), http.MethodGet, target, nil) // optional cards wait for a real visit
	if err != nil {
		return
	}
	s.dashboard(discardPage{http.Header{}}, r)
}

// discardPage is a response nobody reads.
type discardPage struct{ h http.Header }

func (d discardPage) Header() http.Header         { return d.h }
func (d discardPage) Write(b []byte) (int, error) { return len(b), nil }
func (d discardPage) WriteHeader(int)             {}

// dayText is a date for a short list: "today", "tomorrow", a weekday within
// the week, else the day and month.
func dayText(unix int64) string {
	t, now := time.Unix(unix, 0).Local(), time.Now()
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	days := int(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Sub(today).Hours() / 24)
	switch {
	case days == 0:
		return "today"
	case days == 1:
		return "tomorrow"
	case days == -1:
		return "yesterday"
	case days > 1 && days < 7:
		return t.Format("Monday")
	}
	return t.Format("Jan 2")
}

// ---------- time zone ----------

const tzKey = "display_tz"

// zoneCookie carries the browser's time zone (layout.html sets it).
const zoneCookie = "bt_tz"

var zoneMu sync.Mutex

// loadZone makes the saved time zone the one every page shows times in. The
// server itself often runs in UTC, which put "tomorrow" on things airing
// tonight.
func (s *Server) loadZone() {
	if v, _ := s.st.GetKV(context.Background(), tzKey); v != "" {
		if loc, err := time.LoadLocation(v); err == nil {
			zoneMu.Lock()
			time.Local = loc
			zoneMu.Unlock()
		}
	}
}

// learnZone saves the browser's time zone when it differs from the one in use.
func (s *Server) learnZone(r *http.Request) {
	c, err := r.Cookie(zoneCookie)
	if err != nil || c.Value == "" || len(c.Value) > 64 {
		return
	}
	name, err := url.QueryUnescape(c.Value)
	if err != nil {
		return
	}
	zoneMu.Lock()
	current := time.Local.String()
	zoneMu.Unlock()
	if name == current {
		return
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return
	}
	zoneMu.Lock()
	time.Local = loc
	zoneMu.Unlock()
	s.log.Info("times are now shown in the browser's time zone", "zone", name)
	// Saved behind the page: an import holding the write lock would
	// otherwise make this request wait for it.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.st.SetKV(ctx, tzKey, name); err != nil {
			s.log.Debug("time zone not saved; the next page after a restart learns it again", "err", err)
		}
	}()
}

// soonWhen is when a Coming soon item happens: "today 7:30 pm", "Fri Dec 5,
// 8:00 pm", or a date alone for movies, whose release dates have no time.
func soonWhen(unix int64, dateOnly bool) string {
	t := time.Unix(unix, 0)
	if dateOnly {
		t = t.UTC()
		d := dayText(time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.Local).Unix())
		if d == "today" || d == "tomorrow" || d == "yesterday" {
			return d + ", " + t.Format("Mon Jan 2")
		}
		return t.Format("Mon Jan 2")
	}
	t = t.Local()
	clock := strings.ToLower(t.Format("3:04 pm"))
	switch d := dayText(unix); d {
	case "today", "tomorrow", "yesterday":
		return d + " " + clock + " (" + t.Format("Mon Jan 2") + ")"
	}
	return t.Format("Mon Jan 2") + ", " + clock
}

// dateText says when a YYYY-MM-DD date is, the way dayText does.
func dateText(ymd string) string {
	t, err := time.ParseInLocation("2006-01-02", ymd, time.Local)
	if err != nil {
		return ymd
	}
	day := dayText(t.Unix())
	if full := t.Format("Jan 2, 2006"); !strings.HasPrefix(full, day) {
		return day + ", " + full
	}
	return t.Format("Jan 2, 2006")
}
