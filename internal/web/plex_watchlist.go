package web

import (
	"context"
	"net/http"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// plexPushView is the Watchlist page's Plex box: nil when the setting is off
// or for other lists.
func (s *Server) plexPushView(ctx context.Context, listID int64) M {
	if listID != 0 || !s.cfg.PlexWatchlist || !s.eng.HasPlex() {
		return nil
	}
	running := false
	for _, j := range s.eng.Jobs.List() {
		running = running || (j.Name == core.PlexWatchlistJob && j.Running)
	}
	return M{"Writes": s.eng.PlexWatchlistOn(), "Last": s.eng.LastPlexWatchlistRun(ctx), "Running": running}
}

func (s *Server) watchlistPlexPush(w http.ResponseWriter, r *http.Request) {
	switch {
	case !s.eng.PlexWatchlistOn():
		s.flash(w, r, "/watchlist", "Nothing was added: turn on “Add my watchlist to Plex's watchlist” and “Allow changes to Plex” in Settings first.")
	case s.eng.StartPlexWatchlistPush():
		s.flash(w, r, "/watchlist", "Adding your watchlist to Plex. It only adds, and takes a few minutes for a long list; see Jobs.")
	default:
		s.flash(w, r, "/watchlist", "Already adding your watchlist to Plex; see Jobs.")
	}
}
