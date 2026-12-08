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
