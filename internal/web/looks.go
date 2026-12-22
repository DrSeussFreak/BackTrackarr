package web

// View-model helpers for the look of the pages: poster thumbnails for rows
// and lists, and the dashboard's activity heatmap and weekly sparkline.

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// ---------- posters ----------

var plexKey = regexp.MustCompile(`^[0-9]+$`)

const posterKeep = 10 * time.Minute

type posterHit struct {
	url string
	at  time.Time
}

var posterCache = struct {
	sync.Mutex
	m map[string]posterHit
}{m: map[string]posterHit{}}

// posterURL finds a poster for a show or a movie known only by name, as the
// top lists and Continue watching have them ("Heat (1995)" for a movie). It
// reads your Plex library as BackTrackarr last saw it, so it never waits on
// another service. "" means none is known; pages show a lettered tile.
func (s *Server) posterURL(kind, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	key := fmt.Sprintf("%p|%s|%s", s.st, kind, name)
	posterCache.Lock()
	hit, ok := posterCache.m[key]
	posterCache.Unlock()
	if ok {
		if time.Since(hit.at) >= posterKeep {
			s.queuePoster(posterJob{s, key, kind, name}) // looked up again behind the page
		}
		return hit.url
	}
	return s.lookupPoster(key, kind, name)
}

func (s *Server) lookupPoster(key, kind, name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	u := ""
	switch kind {
	case "show", model.Episode:
		if hits, _ := s.st.PlexShows(ctx, name); len(hits) > 0 && plexKey.MatchString(hits[0].RatingKey) {
			u = "/art/plex/" + url.PathEscape(hits[0].RatingKey)
		}
	case model.Movie:
		title, year := name, 0
		if m := nameYear.FindStringSubmatch(name); m != nil {
			title = m[1]
			year, _ = strconv.Atoi(m[2])
		}
		if hits, _ := s.st.PlexMovies(ctx, title, year); len(hits) > 0 && plexKey.MatchString(hits[0].RatingKey) {
			u = "/art/plex/" + url.PathEscape(hits[0].RatingKey)
		}
	}
	posterCache.Lock()
	if len(posterCache.m) > 5000 {
		posterCache.m = map[string]posterHit{}
	}
	posterCache.m[key] = posterHit{u, time.Now()}
	posterCache.Unlock()
	return u
}

// posterJob is a poster to look up again because the one held is old.
type posterJob struct {
	s               *Server
	key, kind, name string
}

// posterQueue holds posters waiting to be looked up again. One goroutine
// works through it, so a page full of old posters doesn't start dozens of
// lookups at once, and no page waits on them: before, a page with forty
// posters made forty lookups every ten minutes while the visitor waited.
var posterQueue = struct {
	sync.Mutex
	want    map[string]posterJob
	running bool
}{want: map[string]posterJob{}}

func (s *Server) queuePoster(j posterJob) {
	posterQueue.Lock()
	defer posterQueue.Unlock()
	if len(posterQueue.want) < 5000 {
		posterQueue.want[j.key] = j
	}
	if posterQueue.running {
		return
	}
	posterQueue.running = true
	go func() {
		for {
			posterQueue.Lock()
			var next posterJob
			found := false
			for k, j := range posterQueue.want {
				next, found = j, true
				delete(posterQueue.want, k)
				break
			}
			if !found {
				posterQueue.running = false
				posterQueue.Unlock()
				return
			}
			posterQueue.Unlock()
			next.s.lookupPoster(next.key, next.kind, next.name)
		}
	}()
}

// rowPoster is the picture for one play: the show's poster for an episode
// (an episode still is too small to read), the movie's own poster otherwise.
func (s *Server) rowPoster(m model.Media) string {
	switch m.Kind {
	case model.Episode:
		if u := s.posterURL("show", m.ShowTitle); u != "" {
			return u
		}
	case model.Movie:
	default:
		return ""
	}
	if plexKey.MatchString(m.PlexKey) {
		return "/art/plex/" + m.PlexKey
	}
	return ""
}

// initial is the letter on a tile that has no poster.
func initial(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(s, "The "), "A "))
	for _, r := range s {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// ---------- activity ----------

// activityDay is one square of the heatmap.
type activityDay struct {
	Date   string // "Mon 2 Dec 2026"
	N      int
	Level  int // 0 (none) to 4 (busiest)
	X, Y   int // position in the SVG
	Future bool
}

type monthLabel struct {
	Name string
	X    int
}

// Activity is the last year of plays, day by day, for the heatmap, plus the
// last twelve weeks for a sparkline.
type Activity struct {
	Days       []activityDay
	Months     []monthLabel
	Width      int
	Total      int
	ActiveDays int
	BestDay    int
	Streak     int // days in a row with a play, ending today or yesterday
	Weeks      []int
	WeekMax    int
	Spark      string // polyline points, 120 by 28
	SparkArea  string // the same line closed along the bottom
	ThisWeek   int
	LastWeek   int
	Pending    bool // being counted for the first time; nothing to show yet
}

const (
	heatCell = 12 // square plus gap
	heatTop  = 16 // room for month names
	heatLeft = 28 // room for day names
)

var activityCache = struct {
	sync.Mutex
	m    map[string]activityHit
	busy map[string]chan struct{} // being worked out behind a page; closed when done
}{m: map[string]activityHit{}, busy: map[string]chan struct{}{}}

// activityKeep is how long a heatmap is shown before it is worked out again.
const activityKeep = 2 * time.Minute

// homeWait is the most the home page waits for a section being worked out
// for the first time. After that the section says it is on its way, and the
// work carries on behind the page.
const homeWait = 300 * time.Millisecond

type activityHit struct {
	a  *Activity
	at time.Time
}

// activity counts movie and episode plays per day for the last 53 weeks. A
// heatmap already worked out is shown at once; once it is older than
// activityKeep it is worked out again behind the page. The first one for a
// person is waited for at most homeWait; after that the page gets a Pending
// heatmap and the count carries on behind it. Reading a year of plays on a
// long history kept the home page waiting.
func (s *Server) activity(ctx context.Context, user string, hidden []string) *Activity {
	key := fmt.Sprintf("%p|%s", s.st, user)
	if len(hidden) > 0 { // what is hidden from them is counted apart
		key += "|hide:" + strings.Join(hidden, ",")
	}
	activityCache.Lock()
	hit, ok := activityCache.m[key]
	var done chan struct{}
	if !ok || time.Since(hit.at) >= activityKeep {
		done = activityCache.busy[key]
		if done == nil {
			done = make(chan struct{})
			activityCache.busy[key] = done
			go func() {
				bctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				s.fillActivity(bctx, key, user, hidden)
				activityCache.Lock()
				delete(activityCache.busy, key)
				activityCache.Unlock()
				close(done)
			}()
		}
	}
	activityCache.Unlock()
	if ok {
		return hit.a
	}
	timer := time.NewTimer(homeWait)
	defer timer.Stop()
	select {
	case <-done:
		activityCache.Lock()
		hit, ok = activityCache.m[key]
		activityCache.Unlock()
		if ok {
			return hit.a
		}
		return nil // couldn't be counted
	case <-timer.C:
	case <-ctx.Done():
	}
	return &Activity{Pending: true}
}

func (s *Server) fillActivity(ctx context.Context, key, user string, hidden []string) *Activity {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	start := today.AddDate(0, 0, -7*52-int(today.Weekday())) // a Sunday, 53 columns back
	counts := map[string]int{}
	ids, err := s.st.HiddenMedia(ctx, hidden)
	if err != nil {
		s.log.Warn("activity", "err", err)
		return nil
	}
	rows, err := s.st.DB.QueryContext(ctx, `SELECT p.watched_at FROM plays p JOIN media m ON m.id=p.media_id
		WHERE p.watched_at >= ?1 AND m.kind IN ('movie','episode') AND (?2='' OR p.user=?2)
		AND p.media_id NOT IN (SELECT value FROM json_each(?3))`, start.Unix(), user, ids)
	if err != nil {
		s.log.Warn("activity", "err", err)
		return nil
	}
	for rows.Next() {
		var at int64
		if rows.Scan(&at) == nil {
			counts[time.Unix(at, 0).In(time.Local).Format("2006-01-02")]++
		}
	}
	rows.Close()

	a := &Activity{}
	maxN := 0
	for _, n := range counts {
		maxN = max(maxN, n)
	}
	a.BestDay = maxN
	lastMonth := -1
	col := 0
	for d := start; !d.After(today.AddDate(0, 0, 6-int(today.Weekday()))); d = d.AddDate(0, 0, 1) {
		col = int(d.Sub(start).Hours()+12) / 24 / 7
		n := counts[d.Format("2006-01-02")]
		day := activityDay{Date: d.Format("Mon 2 Jan 2006"), N: n, X: heatLeft + col*heatCell, Y: heatTop + int(d.Weekday())*heatCell, Future: d.After(today)}
		if n > 0 {
			day.Level = min(4, 1+(n-1)*4/max(maxN, 1))
			a.Total += n
			a.ActiveDays++
		}
		a.Days = append(a.Days, day)
		if d.Day() <= 7 && d.Weekday() == time.Sunday && int(d.Month()) != lastMonth && col < 52 {
			a.Months = append(a.Months, monthLabel{d.Format("Jan"), heatLeft + col*heatCell})
			lastMonth = int(d.Month())
		}
	}
	a.Width = heatLeft + (col+1)*heatCell

	// Streak: days in a row, counting back from today (or yesterday, so a
	// streak isn't lost before the evening's watching).
	d := today
	if counts[d.Format("2006-01-02")] == 0 {
		d = d.AddDate(0, 0, -1)
	}
	for counts[d.Format("2006-01-02")] > 0 {
		a.Streak++
		d = d.AddDate(0, 0, -1)
	}

	// Twelve weeks, oldest first, each ending on the same weekday as today.
	a.Weeks = make([]int, 12)
	for i := range a.Weeks {
		end := today.AddDate(0, 0, -7*(11-i))
		for j := 0; j < 7; j++ {
			a.Weeks[i] += counts[end.AddDate(0, 0, -j).Format("2006-01-02")]
		}
		a.WeekMax = max(a.WeekMax, a.Weeks[i])
	}
	a.ThisWeek, a.LastWeek = a.Weeks[11], a.Weeks[10]
	a.Spark, a.SparkArea = sparkline(a.Weeks, 120, 28)

	activityCache.Lock()
	if len(activityCache.m) > 200 {
		activityCache.m = map[string]activityHit{}
	}
	activityCache.m[key] = activityHit{a, time.Now()}
	activityCache.Unlock()
	return a
}

// sparkline turns counts into SVG polyline points w wide and h high, and the
// same line closed along the bottom for a soft fill.
func sparkline(v []int, w, h int) (string, string) {
	if len(v) < 2 {
		return "", ""
	}
	top := 1
	for _, n := range v {
		top = max(top, n)
	}
	var b strings.Builder
	for i, n := range v {
		if i > 0 {
			b.WriteByte(' ')
		}
		x := float64(i) * float64(w) / float64(len(v)-1)
		y := float64(h-2) - float64(n)*float64(h-4)/float64(top)
		fmt.Fprintf(&b, "%.1f,%.1f", x, y)
	}
	line := b.String()
	return line, fmt.Sprintf("0,%d %s %d,%d", h, line, w, h)
}

func init() {
	funcs["initial"] = initial
	funcs["poster"] = func(string, string) string { return "" } // replaced per server in New
	funcs["rowposter"] = func(model.Media) string { return "" } // replaced per server in New
	funcs["trend"] = func(now, before int) string {
		switch {
		case before == 0 && now == 0:
			return ""
		case before == 0:
			return "up"
		case now > before:
			return "up"
		case now < before:
			return "down"
		}
		return "same"
	}
}
