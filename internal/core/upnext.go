package core

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Continue watching: what to watch next, worked out from what someone has
// watched and what Plex, Sonarr and Radarr hold. Nothing here changes
// anything; it only reads.

// NextEpisode is the next unwatched episode of a show someone is watching.
type NextEpisode struct {
	Show        string `json:"show"`
	Season      int    `json:"season"`
	Episode     int    `json:"episode"`
	Title       string `json:"title,omitempty"`
	More        int    `json:"more"` // unwatched episodes after this one
	LastWatched int64  `json:"last_watched"`
	Added       int64  `json:"added,omitempty"` // when Plex got this episode
}

// NextMovie is an unwatched movie from a series someone has started.
type NextMovie struct {
	Title  string `json:"title"`
	Year   int    `json:"year,omitempty"`
	Series string `json:"series"`
	Kind   string `json:"kind"`  // sequel | prequel | same series
	After  string `json:"after"` // the movie from the series they watched last
	seen   int64
}

// ComingSoon is an episode or movie Sonarr or Radarr expects.
type ComingSoon struct {
	Kind     string `json:"kind"` // episode | movie | album | book | comic
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"` // S02E05 and the episode's name
	What     string `json:"what"`             // airs | in cinemas | digital release | physical release
	At       int64  `json:"at"`
	Here     bool   `json:"here,omitempty"` // the file has already arrived
	From     string `json:"from"`
	Season   int    `json:"season,omitempty"`
	Episode  int    `json:"episode,omitempty"`
	DateOnly bool   `json:"date_only,omitempty"` // a movie release: a day, not a time
}

// UpNext is everything the Continue watching section shows for one person.
type UpNext struct {
	User        string        `json:"user"`
	Episodes    []NextEpisode `json:"episodes"`
	Movies      []NextMovie   `json:"movies"`
	Soon        []ComingSoon  `json:"coming_soon"`
	SoonPending bool          `json:"coming_soon_pending,omitempty"` // still asking Sonarr and Radarr
	SoonProblem string        `json:"coming_soon_problem,omitempty"`
	At          int64         `json:"at"`
	Pending     bool          `json:"pending,omitempty"` // still being worked out for the first time
}

const (
	upNextShows    = 40                   // how many recently watched shows to look at
	upNextSince    = 180 * 24 * time.Hour // a show not watched in this long has been dropped
	upNextKeep     = 3 * time.Minute
	upNextMovies   = 30 * time.Minute
	comingSoonKeep = 30 * time.Minute
	comingSoonTV   = 14 * 24 * time.Hour
	comingSoonFilm = 90 * 24 * time.Hour
	upNextMax      = 12
)

type upNextCache struct {
	mu     sync.Mutex
	people map[string]upNextEntry
	busy   map[string]bool          // being brought up to date behind a page
	first  map[string]chan struct{} // being worked out for the first time, behind a page
	movies []store.ArrMovie
	movAt  time.Time
	soon   []ComingSoon
	soonAt time.Time
	soonOK bool
	soonEr string
	asking bool
}

type upNextEntry struct {
	at  time.Time
	eps []NextEpisode
	mov []NextMovie
}

// UpNext returns what someone could watch next. Episodes and movies are kept
// for a few minutes. Coming soon is asked of Sonarr and Radarr in the
// background, so a slow or unreachable one never holds up the page.
func (e *Engine) UpNext(ctx context.Context, user string) (*UpNext, error) {
	return e.upNext(ctx, user, 0)
}

// UpNextNow is UpNext for a page that mustn't wait: the first time for a
// person it waits at most wait, then answers with Pending set and nothing
// listed while the list is worked out behind it.
func (e *Engine) UpNextNow(ctx context.Context, user string, wait time.Duration) (*UpNext, error) {
	return e.upNext(ctx, user, wait)
}

func (e *Engine) upNext(ctx context.Context, user string, wait time.Duration) (*UpNext, error) {
	c := &e.next
	c.mu.Lock()
	ent, ok := c.people[user]
	c.mu.Unlock()
	pending := false
	switch {
	case !ok && wait <= 0: // the first time for this person: work it out now
		var err error
		if ent, err = e.fillUpNext(ctx, user); err != nil {
			return nil, err
		}
	case !ok:
		// The first time, for a page: work it out behind the page, and wait
		// for it only briefly.
		c.mu.Lock()
		done := c.first[user]
		if done == nil {
			if c.first == nil {
				c.first = map[string]chan struct{}{}
			}
			done = make(chan struct{})
			c.first[user] = done
			go func() {
				bctx, cancel := context.WithTimeout(e.ctx, 2*time.Minute)
				defer cancel()
				if _, err := e.fillUpNext(bctx, user); err != nil {
					e.log.Warn("continue watching", "user", user, "err", err)
				}
				c.mu.Lock()
				delete(c.first, user)
				c.mu.Unlock()
				close(done)
			}()
		}
		c.mu.Unlock()
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-done:
			c.mu.Lock()
			ent, ok = c.people[user]
			c.mu.Unlock()
			if !ok {
				return nil, fmt.Errorf("couldn't work out what %s could watch next", user)
			}
		case <-timer.C:
			pending = true
		case <-ctx.Done():
			pending = true
		}
	case time.Since(ent.at) > upNextKeep:
		// Show what is held and bring it up to date behind the page: on a
		// large library this takes a moment, and the dashboard shouldn't wait.
		c.mu.Lock()
		if !c.busy[user] {
			if c.busy == nil {
				c.busy = map[string]bool{}
			}
			c.busy[user] = true
			go func() {
				bctx, cancel := context.WithTimeout(e.ctx, 2*time.Minute)
				defer cancel()
				_, _ = e.fillUpNext(bctx, user)
				c.mu.Lock()
				delete(c.busy, user)
				c.mu.Unlock()
			}()
		}
		c.mu.Unlock()
	}
	// Dropped shows are left out here, not when the list is worked out, so
	// Drop and Undrop take effect on the next page load.
	dropped := e.st.DroppedSet(ctx, user)
	eps := make([]NextEpisode, 0, len(ent.eps))
	for _, ep := range ent.eps {
		if !dropped[strings.ToLower(ep.Show)] {
			eps = append(eps, ep)
		}
	}
	out := &UpNext{User: user, Episodes: eps, Movies: ent.mov, Pending: pending}
	if !pending {
		out.At = ent.at.Unix()
	}
	c.mu.Lock()
	soon := c.soon
	out.SoonProblem, out.SoonPending = c.soonEr, !c.soonOK
	stale := !c.soonOK || time.Since(c.soonAt) > comingSoonKeep
	if stale && !c.asking && len(e.cfg.Arr) > 0 {
		c.asking = true
		go e.refreshComingSoon()
	}
	if len(e.cfg.Arr) == 0 {
		out.SoonPending = false
	}
	c.mu.Unlock()
	// An episode that has aired stays for a day, so it can be caught, unless
	// this person has already watched it.
	watched := map[string]map[[2]int]bool{}
	for _, s := range soon {
		if s.Kind == "episode" && dropped[strings.ToLower(s.Title)] {
			continue
		}
		if s.Kind == "episode" && s.At < time.Now().Unix() {
			w, ok := watched[s.Title]
			if !ok {
				w, _ = e.st.WatchedEpisodes(ctx, user, s.Title)
				watched[s.Title] = w
			}
			if w[[2]int{s.Season, s.Episode}] {
				continue
			}
		}
		out.Soon = append(out.Soon, s)
	}
	return out, nil
}

func (e *Engine) fillUpNext(ctx context.Context, user string) (upNextEntry, error) {
	eps, err := e.nextEpisodes(ctx, user)
	if err != nil {
		return upNextEntry{}, err
	}
	mov, err := e.nextMovies(ctx, user)
	if err != nil {
		return upNextEntry{}, err
	}
	ent := upNextEntry{at: time.Now(), eps: eps, mov: mov}
	c := &e.next
	c.mu.Lock()
	if c.people == nil {
		c.people = map[string]upNextEntry{}
	}
	c.people[user] = ent
	c.mu.Unlock()
	return ent, nil
}

// nextEpisodes finds, for each show watched lately, the first episode after
// the last one watched that is in Plex and hasn't been watched. A show with
// nothing new after the last watched episode is left out, however many older
// episodes were skipped.
func (e *Engine) nextEpisodes(ctx context.Context, user string) ([]NextEpisode, error) {
	shows, err := e.st.RecentShows(ctx, user, time.Now().Add(-upNextSince).Unix(), upNextShows)
	if err != nil {
		return nil, err
	}
	var out []NextEpisode
	for _, sh := range shows {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		have, err := e.st.PlexEpisodesOf(ctx, sh.Title)
		if err != nil {
			return nil, err
		}
		if len(have) == 0 {
			continue
		}
		seen, err := e.st.WatchedEpisodes(ctx, user, sh.Title)
		if err != nil {
			return nil, err
		}
		// The furthest episode watched, by season and number. It is taken from
		// the history, not from Plex: someone who deletes what they've watched
		// has none of those episodes left in Plex to find a place by.
		far := [2]int{0, 0}
		for k := range seen {
			if k[0] > 0 && (k[0] > far[0] || (k[0] == far[0] && k[1] > far[1])) {
				far = k
			}
		}
		if far[0] == 0 {
			continue // only specials, or nothing numbered: nothing to continue from
		}
		// The parts of a two-part episode often reach the history as one
		// ("All Good Things..." watched, "All Good Things... (2)" never), so a
		// later part of a watched episode counts as watched.
		seenTitles := map[string]bool{}
		for _, ep := range have {
			if seen[[2]int{ep.Season, ep.Episode}] {
				seenTitles[partTitle(ep.Title)] = true
			}
		}
		var next *NextEpisode
		for _, ep := range have {
			after := ep.Season > far[0] || (ep.Season == far[0] && ep.Episode > far[1])
			if !after || seen[[2]int{ep.Season, ep.Episode}] {
				continue
			}
			if t := partTitle(ep.Title); t != "" && t != strings.ToLower(strings.TrimSpace(ep.Title)) && seenTitles[t] {
				continue
			}
			if next == nil {
				next = &NextEpisode{Show: sh.Title, Season: ep.Season, Episode: ep.Episode, Title: ep.Title, LastWatched: sh.Last, Added: ep.Added}
			} else {
				next.More++
			}
		}
		if next != nil {
			out = append(out, *next)
		}
	}
	return out, nil // already most recently watched first
}

// nextMovies finds unwatched movies, with a file, in a Radarr collection the
// person has watched something from: one per collection, the next in order.
func (e *Engine) nextMovies(ctx context.Context, user string) ([]NextMovie, error) {
	c := &e.next
	c.mu.Lock()
	all, fresh := c.movies, time.Since(c.movAt) < upNextMovies
	c.mu.Unlock()
	if !fresh {
		var err error
		if all, err = e.st.RadarrMovies(ctx); err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.movies, c.movAt = all, time.Now()
		c.mu.Unlock()
	}
	series := map[int][]store.ArrMovie{}
	for _, m := range all {
		if m.SeriesID != 0 && m.TMDB != 0 && !e.arrIsAdult(m.Instance) {
			series[m.SeriesID] = append(series[m.SeriesID], m)
		}
	}
	var out []NextMovie
	for _, members := range series {
		if len(members) < 2 {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		sort.SliceStable(members, func(a, b int) bool { return members[a].Year < members[b].Year })
		type seenAt struct {
			i  int
			at int64
		}
		var watched []seenAt
		at := make([]int64, len(members))
		done := map[int]bool{} // the same movie can be in two Radarrs
		for i, m := range members {
			at[i] = e.st.MovieWatchedAt(ctx, user, m.TMDB)
			if at[i] > 0 {
				watched = append(watched, seenAt{i, at[i]})
				done[m.TMDB] = true
			}
		}
		if len(watched) == 0 {
			continue
		}
		latest := watched[0]
		for _, w := range watched {
			if w.at > latest.at {
				latest = w
			}
		}
		firstYear, lastYear := members[watched[0].i].Year, members[watched[len(watched)-1].i].Year
		pick := -1
		for i, m := range members { // the next one after the newest watched, else the earliest unwatched
			if at[i] == 0 && m.HasFile && !done[m.TMDB] && m.Year > lastYear {
				pick = i
				break
			}
		}
		if pick < 0 {
			for i, m := range members {
				if at[i] == 0 && m.HasFile && !done[m.TMDB] {
					pick = i
					break
				}
			}
		}
		if pick < 0 {
			continue
		}
		m := members[pick]
		kind := "same series"
		switch {
		case m.Year > lastYear:
			kind = "sequel"
		case m.Year < firstYear:
			kind = "prequel"
		}
		name := m.Series
		if name == "" {
			name = "the same series"
		}
		// Radarr may write a name differently from Plex. The name on record here
		// is the one that leads to the movie's poster and page.
		after := members[latest.i].Title
		if rec, ok := e.st.MovieByTMDB(ctx, m.TMDB); ok && rec.Title != "" {
			m.Title = rec.Title
		}
		if rec, ok := e.st.MovieByTMDB(ctx, members[latest.i].TMDB); ok && rec.Title != "" {
			after = rec.Title
		}
		out = append(out, NextMovie{Title: m.Title, Year: m.Year, Series: name, Kind: kind, After: after, seen: latest.at})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].seen > out[b].seen })
	if len(out) > upNextMax {
		out = out[:upNextMax]
	}
	return out, nil
}

func (e *Engine) arrIsAdult(instance string) bool {
	for _, a := range e.cfg.Arr {
		if a.Name == instance {
			return a.Adult
		}
	}
	return false
}

// refreshComingSoon asks every Sonarr and Radarr for its calendar.
func (e *Engine) refreshComingSoon() {
	ctx, cancel := context.WithTimeout(e.ctx, 40*time.Second)
	defer cancel()
	now := time.Now()
	var soon []ComingSoon
	var failed []string
	for _, inst := range e.cfg.Arr {
		if inst.Adult || inst.URL == "" {
			continue
		}
		a := arrClient{inst}
		day := func(t time.Time) string { return t.UTC().Format("2006-01-02") }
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
			q := url.Values{"start": {day(now.Add(-24 * time.Hour))}, "end": {day(now.Add(comingSoonTV))}, "includeSeries": {"true"}}
			if err := a.do(ctx, http.MethodGet, "/calendar", q, nil, &eps); err != nil {
				failed = append(failed, inst.Name)
				continue
			}
			for _, ep := range eps {
				t, err := time.Parse(time.RFC3339, ep.Air)
				if err != nil || ep.Series.Title == "" || t.Before(now.Add(-24*time.Hour)) {
					continue
				}
				detail := episodeCode(ep.Season, ep.Episode)
				if ep.Title != "" && !strings.EqualFold(ep.Title, "TBA") {
					detail += " · " + ep.Title
				}
				soon = append(soon, ComingSoon{Kind: "episode", Title: ep.Series.Title, Detail: detail, What: "airs", At: t.Unix(), Here: ep.HasFile, From: inst.Name,
					Season: ep.Season, Episode: ep.Episode})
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
			q := url.Values{"start": {day(now)}, "end": {day(now.Add(comingSoonFilm))}}
			if err := a.do(ctx, http.MethodGet, "/calendar", q, nil, &movies); err != nil {
				failed = append(failed, inst.Name)
				continue
			}
			for _, m := range movies {
				if m.HasFile || m.Title == "" {
					continue
				}
				// The first release still ahead: that is the next thing to happen.
				best, what := time.Time{}, ""
				for _, r := range []struct{ v, what string }{{m.Cinemas, "in cinemas"}, {m.Digital, "digital release"}, {m.Physical, "physical release"}} {
					t, err := time.Parse(time.RFC3339, r.v)
					if err != nil || t.Before(now.Add(-12*time.Hour)) || t.After(now.Add(comingSoonFilm)) {
						continue
					}
					if best.IsZero() || t.Before(best) {
						best, what = t, r.what
					}
				}
				if best.IsZero() {
					continue
				}
				soon = append(soon, ComingSoon{Kind: "movie", Title: m.Title, Detail: yearText(m.Year), What: what, At: best.Unix(), From: inst.Name, DateOnly: true})
			}
		}
	}
	sort.SliceStable(soon, func(a, b int) bool { return soon[a].At < soon[b].At })
	dropped := e.st.DroppedSet(ctx, e.defaultUser(ctx)) // notices go to the main person's channels
	for _, s := range soon {                            // aired and here: worth saying, once
		if s.Kind == "episode" && s.Here && s.At <= now.Unix() && !dropped[strings.ToLower(s.Title)] {
			e.notifyOnce(ctx, "ready|"+strings.ToLower(s.Title)+"|"+s.Detail, Notice{Event: "ready", Title: s.Title + " " + s.Detail,
				URL: "/show?" + url.Values{"t": {s.Title}, "s": {strconv.Itoa(s.Season)}}.Encode(), Fields: [][2]string{{"Aired", time.Unix(s.At, 0).Local().Format("Mon Jan 2, 3:04 pm")}, {"From", s.From}}})
		}
	}
	c := &e.next
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asking = false
	c.soonEr = ""
	if len(failed) > 0 {
		c.soonEr = "Couldn't reach " + strings.Join(failed, " or ") + ", so its releases are missing."
		if c.soonOK && len(soon) == 0 {
			c.soonAt = time.Now() // keep the last good list rather than emptying it
			return
		}
	}
	c.soon, c.soonAt, c.soonOK = soon, time.Now(), true
}

var partSuffix = regexp.MustCompile(`(?i)\s*(\(\s*(\d+|part\s*\d+)\s*\)|[,:-]?\s*part\s*(\d+|one|two|three|i{1,3}))\s*$`)

// partTitle is an episode title without a "(2)" or "Part 2" ending, in lower
// case, so the parts of one story compare equal.
func partTitle(t string) string {
	return strings.ToLower(strings.TrimSpace(partSuffix.ReplaceAllString(strings.TrimSpace(t), "")))
}

func episodeCode(season, episode int) string {
	return fmt.Sprintf("S%02dE%02d", season, episode)
}

func yearText(y int) string {
	if y == 0 {
		return ""
	}
	return strconv.Itoa(y)
}
