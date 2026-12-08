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
	if ok && time.Since(hit.at) < posterKeep {
		return hit.url
	}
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
}

const (
	heatCell = 12 // square plus gap
	heatTop  = 16 // room for month names
	heatLeft = 28 // room for day names
)

var activityCache = struct {
	sync.Mutex
	m map[string]activityHit
}{m: map[string]activityHit{}}

type activityHit struct {
	a  *Activity
	at time.Time
}

// activity counts movie and episode plays per day for the last 53 weeks.
func (s *Server) activity(ctx context.Context, user string) *Activity {
	key := fmt.Sprintf("%p|%s", s.st, user)
	activityCache.Lock()
	hit, ok := activityCache.m[key]
	activityCache.Unlock()
	if ok && time.Since(hit.at) < 2*time.Minute {
		return hit.a
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	start := today.AddDate(0, 0, -7*52-int(today.Weekday())) // a Sunday, 53 columns back
	counts := map[string]int{}
	rows, err := s.st.DB.QueryContext(ctx, `SELECT p.watched_at FROM plays p JOIN media m ON m.id=p.media_id
		WHERE p.watched_at >= ?1 AND m.kind IN ('movie','episode') AND (?2='' OR p.user=?2)`, start.Unix(), user)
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
