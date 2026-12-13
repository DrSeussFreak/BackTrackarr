package core

// Ratings given in the web UI, check-ins ("I'm watching this now") and the
// release calendar. None of this writes to Plex: a rating or a check-in is
// kept here and queued for the connected services that take it.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

const (
	webRatingSource = "manual-web" // "this app" on the title page
	checkinSource   = "checkin"
	checkinPlayer   = "Check-in"
)

// ratesKinds is which services take a rating, and for which kinds. Plex is
// never one of them: ratings given here are never written to Plex.
var ratesKinds = map[string][]string{
	"trakt":       {model.Movie, model.Episode},
	"simkl":       {model.Movie}, // Simkl rates movies and whole shows
	"mdblist":     {model.Movie, model.Episode},
	"anilist":     {model.Movie},
	"myanimelist": {model.Movie},
}

// ownerFlag says whether user is the Plex server's owner, which decides
// whether their activity goes out when no scrobble users are set.
func (e *Engine) ownerFlag(ctx context.Context, user string) bool {
	owner := e.plexOwnerName(ctx)
	return owner == "" || strings.EqualFold(owner, user)
}

// RatingTargets names the ready services a rating of this kind would go to.
func (e *Engine) RatingTargets(ctx context.Context, kind string) []string {
	var out []string
	for _, s := range e.sinks {
		kinds, ok := ratesKinds[s.Kind()]
		if !ok || !s.Ready(ctx) {
			continue
		}
		for _, k := range kinds {
			if k == kind {
				out = append(out, s.Label())
				break
			}
		}
	}
	return out
}

// ErrNotRateable is returned for anything but a movie or an episode.
var ErrNotRateable = errors.New("only movies and episodes can be rated here")

// RateTitle saves one person's rating of a movie or episode (1 to 10 in
// half steps; 0 clears it) and queues it for the services that take
// ratings. It returns those services. Clearing a rating is kept here only:
// the services keep theirs.
func (e *Engine) RateTitle(ctx context.Context, mediaID int64, user string, rating float64) ([]string, error) {
	if math.IsNaN(rating) || rating < 0 || rating > 10 {
		return nil, fmt.Errorf("a rating is 1 to 10")
	}
	rating = math.Round(rating*2) / 2
	if rating > 0 && rating < 1 {
		rating = 1
	}
	m, err := e.st.GetMedia(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	if m.Kind != model.Movie && m.Kind != model.Episode {
		return nil, ErrNotRateable
	}
	ev := model.Event{Action: model.ActRate, Media: m, User: user, Owner: e.ownerFlag(ctx, user), Rating: rating,
		At: time.Now(), Source: webRatingSource, Private: e.st.MediaPrivate(ctx, mediaID)}
	// Relays are skipped: they pass Plex's own webhooks along, and this
	// didn't come from Plex.
	if err := e.Ingest(ctx, ev, true); err != nil {
		return nil, err
	}
	if rating == 0 || !e.allowed(ev) {
		return nil, nil
	}
	return e.RatingTargets(ctx, m.Kind), nil
}

// ---------- check-ins ----------

// ErrNotCheckable is returned for anything but a movie or an episode.
var ErrNotCheckable = errors.New("only movies and episodes can be checked in")

func checkinLength(m model.Media) time.Duration {
	if m.DurationS > 0 {
		return time.Duration(m.DurationS) * time.Second
	}
	if m.Kind == model.Episode {
		return 45 * time.Minute
	}
	return 2 * time.Hour
}

// CheckIn says user is watching a movie or episode now. It shows on Now
// playing, goes to services that show what you're watching (Trakt, Simkl),
// and is recorded as a play when its running time has passed, unless it is
// finished early or cancelled. Any other open check-in of theirs is
// cancelled first.
func (e *Engine) CheckIn(ctx context.Context, mediaID int64, user string) (*store.Checkin, error) {
	m, err := e.st.GetMedia(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	if m.Kind != model.Movie && m.Kind != model.Episode {
		return nil, ErrNotCheckable
	}
	open, err := e.st.OpenCheckins(ctx, user)
	if err != nil {
		return nil, err
	}
	for _, c := range open {
		if c.MediaID == mediaID {
			return &c, nil // already checked in to this one
		}
		if err := e.CancelCheckIn(ctx, c.ID); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	end := now.Add(checkinLength(m))
	id, err := e.st.AddCheckin(ctx, mediaID, user, now, end)
	if err != nil {
		return nil, err
	}
	ev := model.Event{Action: model.ActStart, Media: m, User: user, Owner: e.ownerFlag(ctx, user), Player: checkinPlayer,
		At: now, Source: checkinSource, Private: e.st.MediaPrivate(ctx, mediaID)}
	if err := e.Ingest(ctx, ev, true); err != nil {
		return nil, err
	}
	return e.st.GetCheckin(ctx, id)
}

// FinishCheckIn records an open check-in as a play at the given time (now,
// when zero). ok is false when it was already finished or cancelled.
func (e *Engine) FinishCheckIn(ctx context.Context, id int64, at time.Time) (bool, error) {
	c, err := e.st.GetCheckin(ctx, id)
	if err != nil || c == nil {
		return false, err
	}
	if at.IsZero() {
		at = time.Now()
	}
	ok, err := e.st.CloseCheckin(ctx, id, "done")
	if err != nil || !ok {
		return false, err
	}
	ev := model.Event{Action: model.ActWatched, Media: c.Media, User: c.User, Owner: e.ownerFlag(ctx, c.User), Player: checkinPlayer,
		Progress: 100, At: at, Source: checkinSource, Private: e.st.MediaPrivate(ctx, c.MediaID)}
	return true, e.Ingest(ctx, ev, true)
}

// CancelCheckIn closes an open check-in without recording a play. It leaves
// Now playing here; the services' own "watching now" runs out by itself.
func (e *Engine) CancelCheckIn(ctx context.Context, id int64) error {
	c, err := e.st.GetCheckin(ctx, id)
	if err != nil || c == nil {
		return err
	}
	if _, err := e.st.CloseCheckin(ctx, id, "cancelled"); err != nil {
		return err
	}
	return e.st.DeleteSession(ctx, sessionKey(model.Event{User: c.User, Media: c.Media, Player: checkinPlayer}))
}

// FinishDueCheckIns records check-ins whose running time has passed.
func (e *Engine) FinishDueCheckIns(ctx context.Context) (int, error) {
	due, err := e.st.DueCheckins(ctx, time.Now())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range due {
		ok, err := e.FinishCheckIn(ctx, c.ID, time.Unix(c.EndsAt, 0))
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// RunCheckIns records finished check-ins once a minute.
func (e *Engine) RunCheckIns(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if n, err := e.FinishDueCheckIns(ctx); err != nil && ctx.Err() == nil {
			e.log.Warn("check-ins", "err", err)
		} else if n > 0 {
			e.log.Info("check-ins recorded as plays", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---------- calendar ----------

// Calendar is what Sonarr and Radarr expect between two times, with album,
// book and comic releases from Lidarr, Readarr and Mylar3.
type Calendar struct {
	Items   []ComingSoon `json:"items"`
	Problem string       `json:"problem,omitempty"`
	NoArr   bool         `json:"no_arr,omitempty"` // no Sonarr, Radarr, Lidarr, Readarr or Mylar3 is set up
}

type calendarHit struct {
	cal Calendar
	at  time.Time
}

var calendarCache = struct {
	sync.Mutex
	m map[string]calendarHit
}{m: map[string]calendarHit{}}

const calendarKeep = 15 * time.Minute

// Calendar asks every Sonarr and Radarr (not adult ones) for its calendar
// from from to to. Each movie release (in cinemas, digital, physical) is
// its own entry. Answers are kept for a few minutes.
func (e *Engine) Calendar(ctx context.Context, from, to time.Time) Calendar {
	var out Calendar
	have := false
	for _, inst := range e.cfg.Arr {
		if !inst.Adult && inst.URL != "" && (inst.Kind == "sonarr" || inst.Kind == "radarr") {
			have = true
		}
	}
	if !have && !e.hasMoreCalendar() {
		out.NoArr = true
		return out
	}
	key := fmt.Sprintf("%p|%d|%d", e, from.Unix(), to.Unix())
	calendarCache.Lock()
	hit, ok := calendarCache.m[key]
	calendarCache.Unlock()
	if ok && time.Since(hit.at) < calendarKeep {
		return hit.cal
	}
	day := func(t time.Time) string { return t.UTC().Format("2006-01-02") }
	q := url.Values{"start": {day(from.Add(-24 * time.Hour))}, "end": {day(to.Add(24 * time.Hour))}}
	var failed []string
	for _, inst := range e.cfg.Arr {
		if inst.Adult || inst.URL == "" {
			continue
		}
		a := arrClient{inst}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		switch inst.Kind {
		case "sonarr":
			var eps []struct {
				Season  int    `json:"seasonNumber"`
				Episode int    `json:"episodeNumber"`
				Title   string `json:"title"`
				Air     string `json:"airDateUtc"`
				HasFile bool   `json:"hasFile"`
				Series  struct {
					Title string `json:"title"`
				} `json:"series"`
			}
			sq := url.Values{"includeSeries": {"true"}}
			for k, v := range q {
				sq[k] = v
			}
			if err := a.do(cctx, http.MethodGet, "/calendar", sq, nil, &eps); err != nil {
				failed = append(failed, inst.Name)
				break
			}
			for _, ep := range eps {
				t, err := time.Parse(time.RFC3339, ep.Air)
				if err != nil || ep.Series.Title == "" || t.Before(from) || !t.Before(to) {
					continue
				}
				detail := episodeCode(ep.Season, ep.Episode)
				if ep.Title != "" && !strings.EqualFold(ep.Title, "TBA") {
					detail += " · " + ep.Title
				}
				out.Items = append(out.Items, ComingSoon{Kind: "episode", Title: ep.Series.Title, Detail: detail, What: "airs", At: t.Unix(),
					Here: ep.HasFile, From: inst.Name, Season: ep.Season, Episode: ep.Episode})
			}
		case "radarr":
			var movies []struct {
				Title    string `json:"title"`
				Year     int    `json:"year"`
				HasFile  bool   `json:"hasFile"`
				Cinemas  string `json:"inCinemas"`
				Digital  string `json:"digitalRelease"`
				Physical string `json:"physicalRelease"`
			}
			if err := a.do(cctx, http.MethodGet, "/calendar", q, nil, &movies); err != nil {
				failed = append(failed, inst.Name)
				break
			}
			for _, m := range movies {
				if m.Title == "" {
					continue
				}
				for _, r := range []struct{ v, what string }{{m.Cinemas, "in cinemas"}, {m.Digital, "digital release"}, {m.Physical, "physical release"}} {
					t, err := time.Parse(time.RFC3339, r.v)
					if err != nil || t.Before(from) || !t.Before(to) {
						continue
					}
					out.Items = append(out.Items, ComingSoon{Kind: "movie", Title: m.Title, Detail: yearText(m.Year), What: r.what,
						At: t.Unix(), Here: m.HasFile, From: inst.Name, DateOnly: true})
				}
			}
		}
		cancel()
	}
	more, moreFailed := e.moreCalendar(ctx, from, to)
	out.Items = append(out.Items, more...)
	failed = append(failed, moreFailed...)
	sort.SliceStable(out.Items, func(a, b int) bool {
		if out.Items[a].At != out.Items[b].At {
			return out.Items[a].At < out.Items[b].At
		}
		return out.Items[a].Title < out.Items[b].Title
	})
	if len(failed) > 0 {
		out.Problem = "Couldn't reach " + strings.Join(failed, " or ") + ", so its releases are missing."
	}
	calendarCache.Lock()
	if len(calendarCache.m) > 50 {
		calendarCache.m = map[string]calendarHit{}
	}
	if len(failed) == 0 {
		calendarCache.m[key] = calendarHit{out, time.Now()}
	}
	calendarCache.Unlock()
	return out
}
