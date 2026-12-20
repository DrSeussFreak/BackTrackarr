package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// Preferred release groups (the Upgrades panel on Settings) and the
// "Search for releases" buttons on shows, seasons, episodes and movies.

func (s *Server) registerUpgrades(admin *http.ServeMux) {
	admin.HandleFunc("POST /settings/upgrades", s.upgradesSave)
	admin.HandleFunc("POST /settings/upgrades/apply", s.upgradesApply)
	admin.HandleFunc("POST /arr/search", s.arrSearch)
	admin.HandleFunc("POST /arr/search-all", s.arrSearchAll)
}

func (s *Server) upgradesSave(w http.ResponseWriter, r *http.Request) {
	set := core.UpgradeSettings{On: r.FormValue("on") == "1", Groups: strings.Split(r.FormValue("groups"), ",")}
	if err := s.eng.SetUpgradeSettings(r.Context(), set); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/settings#upgrades", "Saved. Press Send to Sonarr and Radarr if you changed the groups.")
}

func (s *Server) upgradesApply(w http.ResponseWriter, r *http.Request) {
	lines := s.eng.PreferGroups(r.Context())
	s.log.Info("preferred release groups sent", "result", strings.Join(lines, "; "))
	s.flash(w, r, "/settings#upgrades", strings.Join(lines, ". ")+".")
}

// arrSearch asks Sonarr or Radarr to look for releases of one title, season
// or episode, and goes back to the page the button was on.
func (s *Server) arrSearch(w http.ResponseWriter, r *http.Request) {
	t := core.SearchTarget{Kind: r.FormValue("kind"), Title: strings.TrimSpace(r.FormValue("title"))}
	t.Year, _ = strconv.Atoi(r.FormValue("year"))
	t.Season, _ = strconv.Atoi(r.FormValue("season"))
	t.Episode, _ = strconv.Atoi(r.FormValue("episode"))
	back := safeBack(r.FormValue("back"))
	if t.Title == "" || (t.Kind != "show" && t.Kind != "movie") {
		s.flash(w, r, back, "Nothing to search for.")
		return
	}
	what := t.Title
	switch {
	case t.Episode > 0:
		what += " S" + pad2(t.Season) + "E" + pad2(t.Episode)
	case t.Season > 0:
		what += " season " + strconv.Itoa(t.Season)
	}
	who, err := s.eng.SearchReleases(r.Context(), t)
	if err != nil {
		s.flash(w, r, back, "Not searched: "+err.Error()+".")
		return
	}
	s.flash(w, r, back, who+" is searching for "+what+". What it grabs shows up in its queue, and on Notifications if that's on.")
}

// arrSearchAll is the dashboard's Search all: everything missing or below
// its cutoff, in every Sonarr and Radarr.
func (s *Server) arrSearchAll(w http.ResponseWriter, r *http.Request) {
	lines := s.eng.SearchAll(r.Context())
	s.log.Info("search all", "result", strings.Join(lines, "; "))
	s.flash(w, r, "/", strings.Join(lines, ". ")+". What they grab shows in their queues.")
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}
