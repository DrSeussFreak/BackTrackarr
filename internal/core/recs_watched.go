package core

import (
	"context"
	"errors"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// RecWatched handles "Already watched" on a recommendation: the title is set
// aside so it's never suggested again and is treated as watched from then on.
// A movie is also recorded as a play, at the moment the button was pressed,
// and sent to the connected services like any other play. A show has no
// single play to record, so it's only set aside.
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
	if rec.Kind != "movie" {
		return rec.Title, false, nil
	}
	who := user
	if who == "" {
		who = e.defaultUser(ctx)
	}
	m := model.Media{Kind: model.Movie, Title: rec.Title, Year: rec.Year}
	m.IDs.IMDB, m.IDs.TMDB = rec.IMDB, rec.TMDB
	ev := model.Event{Action: model.ActWatched, Media: m, User: who, Owner: true, Progress: 100, At: time.Now(), Source: manualSource}
	if err := e.Ingest(ctx, ev, false); err != nil {
		return rec.Title, false, err
	}
	return rec.Title, true, nil
}
