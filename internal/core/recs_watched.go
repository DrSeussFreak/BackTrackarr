package core

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// RecWatched handles "Already watched" on a recommendation. The title is
// recorded in the person's history as watched when it came out (a movie on
// its release date, a show's episodes on their air dates) and is never
// suggested again. It isn't listed under Set aside, which is only for titles
// someone ignored. Nothing is changed in Plex.
func (e *Engine) RecWatched(ctx context.Context, recID int64) (title string, recorded bool, err error) {
	rec, err := e.st.GetRec(ctx, recID)
	if err != nil {
		return "", false, err
	}
	if rec == nil {
		return "", false, errors.New("that recommendation no longer exists")
	}
	user, err := e.st.RecRunUser(ctx, rec.RunID)
	if err != nil {
		return "", false, err
	}
	if err := e.st.MarkRecWatched(ctx, user, rec.Kind, rec.Title, rec.Year); err != nil {
		return "", false, err
	}
	w := store.WatchedAside{User: user, Kind: rec.Kind, Title: rec.Title, Year: rec.Year, TMDB: rec.TMDB, IMDB: rec.IMDB}
	if rec.Kind != "movie" {
		e.markShowAtRelease([]store.WatchedAside{w})
		return rec.Title, true, nil
	}
	if e.releaseKnown(ctx, w) {
		recorded, err = e.recordMovieAtRelease(ctx, w)
		return rec.Title, recorded, err
	}
	// The release date needs TMDB, which can take seconds: the play is
	// recorded behind the page instead of making it wait.
	if who := e.asideUser(ctx, w); e.seenMovie(ctx, who, w) {
		return rec.Title, false, nil
	}
	go func() {
		ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
		defer cancel()
		if _, err := e.recordMovieAtRelease(ctx, w); err != nil {
			e.log.Warn("couldn't record a watched movie", "title", w.Title, "err", err)
		}
	}()
	return rec.Title, true, nil
}

// releaseKnown says whether a movie's release date can be had without asking
// TMDB: it has no TMDB id, or TMDB's answer is saved.
func (e *Engine) releaseKnown(ctx context.Context, w store.WatchedAside) bool {
	if w.TMDB <= 0 || e.cfg.TMDBKey == "" {
		return true
	}
	_, ok := e.cachedTitleInfo(ctx, "movie", w.TMDB)
	return ok
}

func (e *Engine) asideUser(ctx context.Context, w store.WatchedAside) string {
	if w.User != "" {
		return w.User
	}
	return e.defaultUser(ctx)
}

func (e *Engine) seenMovie(ctx context.Context, who string, w store.WatchedAside) bool {
	seen, err := e.st.SeenSetNow(ctx, who)
	return err == nil && seen["movie|"+store.NormTitle(w.Title)+"|"+strconv.Itoa(w.Year)]
}

// recordMovieAtRelease adds one play on the movie's release date, unless the
// person already has a play of it.
func (e *Engine) recordMovieAtRelease(ctx context.Context, w store.WatchedAside) (bool, error) {
	who := e.asideUser(ctx, w)
	if e.seenMovie(ctx, who, w) {
		return false, nil
	}
	day := ""
	if w.TMDB > 0 {
		day = e.tmdbTitleInfo(ctx, "movie", w.TMDB).Released
	}
	at, _ := releaseTime(day, w.Year)
	if at.IsZero() || at.After(time.Now()) {
		at = time.Now()
	}
	m := model.Media{Kind: model.Movie, Title: w.Title, Year: w.Year}
	m.IDs.IMDB, m.IDs.TMDB = w.IMDB, w.TMDB
	ev := model.Event{Action: model.ActWatched, Media: m, User: who, Owner: true, Progress: 100, At: at, Source: manualSource}
	if err := e.Ingest(ctx, ev, false); err != nil {
		return false, err
	}
	return true, nil
}

// markShowAtRelease records every aired episode of each show on its air date,
// skipping episodes the person already has, as a background job.
func (e *Engine) markShowAtRelease(shows []store.WatchedAside) {
	if len(shows) == 0 {
		return
	}
	run := func(ctx context.Context, report func(string)) error {
		for _, w := range shows {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			sum, err := e.Mark(ctx, MarkRequest{Kind: "show", Show: w.Title, User: w.User, When: "release"}, false, report)
			if err != nil {
				e.log.Warn("couldn't record a watched show", "show", w.Title, "err", err)
				continue
			}
			report(w.Title + ": " + sum)
		}
		return nil
	}
	if !e.Jobs.Start(e.ctx, "mark watched at release", run) {
		go func() { _ = run(e.ctx, func(string) {}) }() // another job is running: don't wait for it
	}
}

const recWatchedBackfillKey = "recwatched_release_v1"

// BackfillRecWatched records, once, the titles set aside as "already watched"
// before they were added to history.
func (e *Engine) BackfillRecWatched(ctx context.Context) int {
	if v, _ := e.st.GetKV(ctx, recWatchedBackfillKey); v != "" {
		return 0
	}
	list, err := e.st.WatchedAsideRecs(ctx)
	if err != nil {
		e.log.Warn("couldn't read titles marked already watched", "err", err)
		return 0
	}
	n := 0
	var shows []store.WatchedAside
	for _, w := range list {
		if w.Kind != "movie" {
			shows = append(shows, w)
			continue
		}
		if ok, err := e.recordMovieAtRelease(ctx, w); err == nil && ok {
			n++
		}
	}
	e.markShowAtRelease(shows)
	_ = e.st.SetKV(ctx, recWatchedBackfillKey, strconv.FormatInt(time.Now().Unix(), 10))
	return n + len(shows)
}

const recWatchedDatesKey = "recwatched_dates_v1"

// FixRecWatchedDates moves, once, the plays "Already watched" added at the
// moment it was pressed (before release dates were used, or while one
// wasn't known) to the release date of the movie, or each episode's air
// date. Only hand-added plays of that title made within a day of the press
// are touched; a date that still isn't known leaves the play as it is.
func (e *Engine) FixRecWatchedDates(ctx context.Context) int {
	if v, _ := e.st.GetKV(ctx, recWatchedDatesKey); v != "" {
		return 0
	}
	list, err := e.st.WatchedAsideRecs(ctx)
	if err != nil {
		e.log.Warn("couldn't read titles marked already watched", "err", err)
		return 0
	}
	moved, waiting := 0, false
	for _, w := range list {
		if ctx.Err() != nil {
			return moved
		}
		n, ok := e.fixAsideDates(ctx, w)
		moved += n
		waiting = waiting || !ok
	}
	if !waiting { // try again next start while a date lookup failed
		_ = e.st.SetKV(ctx, recWatchedDatesKey, strconv.FormatInt(time.Now().Unix(), 10))
	}
	return moved
}

// fixAsideDates moves one title's plays; ok is false when its dates
// couldn't be looked up and it should be tried again.
func (e *Engine) fixAsideDates(ctx context.Context, w store.WatchedAside) (moved int, ok bool) {
	who := e.asideUser(ctx, w)
	plays, err := e.st.ManualPlaysAround(ctx, who, w.Kind, w.Title, w.Year, w.MarkedAt)
	if err != nil || len(plays) == 0 {
		return 0, err == nil
	}
	now := time.Now()
	move := func(p store.AsidePlay, day string, year int, needDay bool) {
		at, exact := releaseTime(day, year)
		if at.IsZero() || at.After(now) || (needDay && !exact) {
			return // no better date known: leave it
		}
		if d := at.Unix() - p.At; d > -86400 && d < 86400 {
			return // already on its date
		}
		if done, err := e.st.MovePlay(ctx, p.ID, at.Unix()); err == nil && done {
			moved++
		}
	}
	if w.Kind == "movie" {
		day := ""
		if w.TMDB > 0 && e.cfg.TMDBKey != "" {
			day = e.tmdbTitleInfo(ctx, "movie", w.TMDB).Released
		}
		for _, p := range plays {
			move(p, day, max(p.Year, w.Year), false)
		}
		return moved, true
	}
	type key struct{ s, e int }
	aired := map[key]string{}
	if inPlex, err := e.st.PlexEpisodes(ctx, w.Title); err == nil {
		for _, p := range inPlex {
			if p.Released != "" {
				aired[key{p.Season, p.Episode}] = p.Released
			}
		}
	}
	missing := false
	for _, p := range plays {
		if aired[key{p.Season, p.Episode}] == "" {
			missing = true
		}
	}
	if missing {
		for _, t := range e.tmdbEpisodes(ctx, w.Title) {
			if t.D != "" && aired[key{t.S, t.E}] == "" {
				aired[key{t.S, t.E}] = t.D
			}
		}
	}
	for _, p := range plays {
		// An episode needs its own air date: the show's year would put
		// every episode on the same day.
		move(p, aired[key{p.Season, p.Episode}], p.Year, true)
	}
	return moved, true
}

// traktWatchToIgnored are the one-off moves, each run once: the Trakt export
// and the WeTrakr export of the same Trakt account.
var traktWatchToIgnored = []struct{ source, key string }{
	{"trakt", "oneoff_trakt_watchlist_to_ignored"},
	{"wetrakr", "oneoff_wetrakr_list_to_ignored"},
}

// MoveTraktWatchlistToIgnored runs once per source: the watchlist and lists
// that came from Trakt (directly or through WeTrakr) were titles to skip,
// not to watch, so they leave the watchlist and are ignored in
// recommendations for everyone who gets them.
func (e *Engine) MoveTraktWatchlistToIgnored(ctx context.Context) int {
	var todo []string
	for _, m := range traktWatchToIgnored {
		if v, _ := e.st.GetKV(ctx, m.key); v == "" {
			todo = append(todo, m.source)
		}
	}
	if len(todo) == 0 {
		return 0
	}
	people := map[string]bool{}
	if list, err := e.st.RecPeople(ctx); err == nil {
		for _, u := range list {
			people[u] = true
		}
	}
	if users, err := e.VisibleUsers(ctx); err == nil {
		for _, u := range users {
			people[u.Name] = true
		}
	}
	if def := e.defaultUser(ctx); def != "" {
		people[def] = true
	}
	var who []string
	for u := range people {
		who = append(who, u)
	}
	total := 0
	for _, m := range traktWatchToIgnored {
		if v, _ := e.st.GetKV(ctx, m.key); v != "" {
			continue
		}
		n, err := e.st.MoveImportedWatchToIgnored(ctx, m.source, who)
		if err != nil {
			e.log.Warn("couldn't move imported watchlist titles to ignored", "source", m.source, "err", err)
			continue
		}
		_ = e.st.SetKV(ctx, m.key, strconv.FormatInt(time.Now().Unix(), 10))
		total += n
	}
	return total
}
