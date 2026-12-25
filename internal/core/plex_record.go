package core

import (
	"context"
	"encoding/json"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// RecordPlexMovie gives a film that is in the copy of Plex, but that nobody
// played yet, a record of its own, so it has a page here. 0 when Plex doesn't
// have it. Nothing is sent anywhere.
func (e *Engine) RecordPlexMovie(ctx context.Context, title string, year int) int64 {
	if title == "" {
		return 0
	}
	l, err := e.st.PlexMovies(ctx, title, year)
	if err != nil {
		return 0
	}
	for _, p := range l {
		md := plex.Metadata{}
		_ = json.Unmarshal(p.Raw, &md)
		md.Type, md.Title, md.Year, md.RatingKey = "movie", p.Title, p.Year, p.RatingKey
		if m, ok := plex.ToMedia(md); ok && e.st.UpsertMedia(ctx, &m) == nil {
			return m.ID
		}
	}
	return 0
}
