package core

import (
	"context"
	"regexp"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// showDates finds when a show's episodes first aired, for recording them as
// watched on their release dates. In order: Plex's own date for the
// episode, TMDB's by the episode's title, TMDB's by season and number, the
// episode's year, and last the day the show itself first aired, so an
// episode is never put on today's date when anything better is known.
type showDates struct {
	plex     map[[2]int]string
	byNum    map[[2]int]string
	byTitle  map[string]string
	premiere string // YYYY-MM-DD, or ""
	year     int    // the show's first year, when no day is known
}

// A title like "Episode 12" says nothing about which episode it is.
var genericEpisode = regexp.MustCompile(`(?i)^(episode|chapter|part)\s*\d+$`)

// showDater gathers a show's dates once, for any number of episodes. year and
// tmdb are hints from the caller (a recommendation's), used when nothing else
// is known.
func (e *Engine) showDater(ctx context.Context, show string, tmdb, year int) *showDates {
	d := &showDates{plex: map[[2]int]string{}, byNum: map[[2]int]string{}, byTitle: map[string]string{}, year: year}
	if inPlex, err := e.st.PlexEpisodes(ctx, show); err == nil {
		for _, p := range inPlex {
			if p.Released != "" {
				d.plex[[2]int{p.Season, p.Episode}] = p.Released
			}
		}
	}
	seen := map[string]int{}
	for _, t := range e.tmdbEpisodes(ctx, show) {
		if t.D == "" {
			continue
		}
		d.byNum[[2]int{t.S, t.E}] = t.D
		if t.T != "" && !genericEpisode.MatchString(t.T) {
			k := store.NormTitle(t.T)
			seen[k]++
			d.byTitle[k] = t.D
		}
	}
	for k, n := range seen {
		if n > 1 { // the same title twice can't tell them apart
			delete(d.byTitle, k)
		}
	}
	if tmdb == 0 && e.cfg.TMDBKey != "" {
		if h, err := e.lookup(ctx, "show", show, year); err == nil && h != nil {
			tmdb = h.IDs.TMDB
		}
	}
	if tmdb > 0 {
		d.premiere = e.tmdbTitleInfo(ctx, "tv", tmdb).Released
	}
	if d.premiere == "" {
		if shows, err := e.st.PlexShows(ctx, show); err == nil && len(shows) > 0 {
			d.premiere = shows[0].Released
			if d.year == 0 {
				d.year = shows[0].Year
			}
		}
	}
	return d
}

// at is when an episode is recorded as watched. exact is false when only a
// year or the show's own first day was known. A zero time means nothing at
// all is known.
func (d *showDates) at(season, episode int, title string, year int) (t time.Time, exact bool) {
	now := time.Now()
	ok := func(t time.Time) bool { return !t.IsZero() && !t.After(now) }
	k := [2]int{season, episode}
	for _, day := range []string{d.plex[k], d.titleDay(title), d.byNum[k]} {
		if t, exact := releaseTime(day, 0); exact && ok(t) {
			return t, true
		}
	}
	if t, _ := releaseTime("", year); ok(t) {
		return t, false
	}
	if t, _ := releaseTime(d.premiere, d.year); ok(t) {
		return t, false
	}
	return time.Time{}, false
}

func (d *showDates) titleDay(title string) string {
	if title == "" || genericEpisode.MatchString(title) {
		return ""
	}
	return d.byTitle[store.NormTitle(title)]
}
