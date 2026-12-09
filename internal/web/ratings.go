package web

import (
	"context"
	"net/http"
	"strings"
)

func (s *Server) routesRatings(admin *http.ServeMux) {
	admin.HandleFunc("POST /ratings/sync", s.ratingsSync)
	admin.HandleFunc("GET /ratings/fill", s.ratingsFillPreview)
	admin.HandleFunc("POST /ratings/fill", s.ratingsFill)
}

// ratedFrom names where a rating came from in plain words.
func ratedFrom(source string) string {
	family, _, _ := strings.Cut(source, "-")
	switch family {
	case "":
		return ""
	case "plex":
		return "Plex"
	case "trakt":
		return "Trakt"
	case "simkl":
		return "Simkl"
	case "jellyfin":
		return "Jellyfin"
	case "emby":
		return "Emby"
	case "tautulli":
		return "Tautulli"
	case "manual":
		return "this app"
	}
	return source
}

func (s *Server) ratingsSync(w http.ResponseWriter, r *http.Request) {
	s.eng.Jobs.Start(s.eng.Context(), "ratings ← plex", func(ctx context.Context, report func(string)) error {
		msg, err := s.eng.SyncRatings(ctx, report)
		if err == nil {
			report(msg)
		}
		return err
	})
	done(w, r, "/sync", "Copying ratings from Plex. It runs in the background.")
}

// ratingsFillPreview shows which ratings would be added to Plex. Nothing
// changes until the person confirms.
func (s *Server) ratingsFillPreview(w http.ResponseWriter, r *http.Request) {
	plan, err := s.eng.PlanRatingFill(r.Context())
	if err != nil {
		s.flash(w, r, "/sync", "Can't check Plex ratings: "+err.Error()+".")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "ratingsfill", M{"Title": "Fill missing Plex ratings", "Nav": "sync", "Plan": plan, "More": plan.Count - len(plan.Examples)})
}

func (s *Server) ratingsFill(w http.ResponseWriter, r *http.Request) {
	started := s.eng.Jobs.Start(s.eng.Context(), "ratings → plex", func(ctx context.Context, report func(string)) error {
		msg, err := s.eng.FillPlexRatings(ctx, report)
		if err == nil {
			report(msg)
		}
		return err
	})
	if !started {
		s.flash(w, r, "/sync", "Ratings are already being added to Plex.")
		return
	}
	s.flash(w, r, "/sync", "Adding your ratings to Plex. Progress shows under Jobs below.")
}
