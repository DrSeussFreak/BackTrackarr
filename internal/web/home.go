package web

import (
	"context"
	"encoding/json"
	"net/http"
)

const homeLayoutKey = "home|layout"

// homeUserKey is one signed-in person's own Home. Without one they get the
// site's layout.
func homeUserKey(user string) string { return homeLayoutKey + "|user|" + user }

// HomeSection is one block (a "card") on the home page.
type HomeSection struct {
	ID     string `json:"id"`
	Title  string `json:"-"`
	Desc   string `json:"-"` // one line for the Add a card gallery
	Hidden bool   `json:"hidden"`
	Wide   bool   `json:"wide"`
}

// homeDefaults is every card Home can show, in its first order. Cards added
// after the first release start hidden, so a saved Home doesn't change until
// its owner adds them from the gallery.
func homeDefaults() []HomeSection {
	return []HomeSection{
		{ID: "now", Title: "Now playing", Desc: "What's playing on Plex right now.", Wide: true},
		{ID: "next", Title: "Continue watching", Desc: "The next episode of each show, sequels, and what's coming soon.", Wide: true},
		{ID: "stats", Title: "Totals", Desc: "Plays, movies, episodes and hours, all time.", Wide: true},
		{ID: "activity", Title: "Activity", Desc: "A heatmap of plays over the last year.", Wide: true},
		{ID: "years", Title: "By year", Desc: "Movies and episodes watched each year."},
		{ID: "shows", Title: "Top shows", Desc: "The shows with the most episodes watched."},
		{ID: "movies", Title: "Most-watched movies", Desc: "Movies watched the most times."},
		{ID: "rewatched", Title: "Most rewatched", Desc: "Titles watched again and again."},
		{ID: "artists", Title: "Top artists", Desc: "The most-played music artists."},
		{ID: "recent", Title: "Recently watched", Desc: "The last few plays.", Wide: true},
		{ID: "shelf", Title: "Books and games totals", Desc: "Books read and games played.", Wide: true},
		{ID: "shelfrecent", Title: "Recently read and played", Desc: "The latest books and games.", Wide: true},
		// Optional cards: hidden until someone adds them.
		{ID: "pick", Title: "Watchlist pick", Desc: "A random title from your watchlist you haven't watched yet.", Hidden: true},
		{ID: "week", Title: "Coming up this week", Desc: "Your shows and movies due in the next 7 days.", Hidden: true},
		{ID: "foryou", Title: "For you", Desc: "Your top 5 recommendations.", Hidden: true},
		{ID: "ratings", Title: "Recent ratings", Desc: "The titles rated most recently.", Hidden: true},
		{ID: "month", Title: "This month", Desc: "Plays and hours so far, compared with last month.", Hidden: true},
		{ID: "onthisday", Title: "On this day", Desc: "What was watched on this date in past years.", Hidden: true},
		{ID: "dropped", Title: "Dropped shows", Desc: "How many shows you've dropped, with a link to undrop them.", Hidden: true},
		{ID: "added", Title: "Library additions", Desc: "What was added to Plex most recently.", Hidden: true},
	}
}

// homeOwner is whose Home is being looked at or saved: the signed-in person
// when sign-in is on, or "" for the site's own layout.
func (s *Server) homeOwner(r *http.Request) string {
	if !s.authEnabled(r.Context()) {
		return ""
	}
	return currentAuth(r).User
}

// homeLayout returns the saved order: the person's own when they have one,
// else the site's. Sections added in later versions appear at the end (the
// optional ones hidden), and ones that no longer exist are ignored.
func (s *Server) homeLayout(ctx context.Context, owner string) []HomeSection {
	defaults := homeDefaults()
	v := ""
	if owner != "" {
		v, _ = s.st.GetKV(ctx, homeUserKey(owner))
	}
	if v == "" {
		v, _ = s.st.GetKV(ctx, homeLayoutKey)
	}
	if v == "" {
		return defaults
	}
	var saved []HomeSection
	if json.Unmarshal([]byte(v), &saved) != nil {
		return defaults
	}
	return mergeHomeLayout(saved, defaults)
}

func mergeHomeLayout(saved, defaults []HomeSection) []HomeSection {
	known := make(map[string]HomeSection, len(defaults))
	for _, d := range defaults {
		known[d.ID] = d
	}
	out := make([]HomeSection, 0, len(defaults))
	seen := map[string]bool{}
	for _, h := range saved {
		d, ok := known[h.ID]
		if !ok || seen[h.ID] {
			continue
		}
		seen[h.ID] = true
		d.Hidden, d.Wide = h.Hidden, h.Wide
		out = append(out, d)
	}
	for _, d := range defaults {
		if !seen[d.ID] {
			out = append(out, d)
		}
	}
	return out
}

func (s *Server) homeSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var saved []HomeSection
	if err := json.Unmarshal([]byte(r.FormValue("layout")), &saved); err != nil {
		http.Error(w, "bad layout", http.StatusBadRequest)
		return
	}
	b, err := json.Marshal(mergeHomeLayout(saved, homeDefaults()))
	if err != nil {
		s.fail(w, err)
		return
	}
	key := homeLayoutKey
	if owner := s.homeOwner(r); owner != "" {
		key = homeUserKey(owner)
	}
	if err := s.st.SetKV(r.Context(), key, string(b)); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// homeReset puts a person's Home back to the site's layout, or, with
// sign-in off, the site's back to the original.
func (s *Server) homeReset(w http.ResponseWriter, r *http.Request) {
	key := homeLayoutKey
	if owner := s.homeOwner(r); owner != "" {
		key = homeUserKey(owner)
	}
	if err := s.st.SetKV(r.Context(), key, ""); err != nil {
		s.fail(w, err)
		return
	}
	done(w, r, "/", "Home is back to the standard cards.")
}

func (s *Server) importEverything(w http.ResponseWriter, r *http.Request) {
	if _, err := s.eng.StartImportEverything(); err != nil {
		s.flash(w, r, "/import", "Couldn't start the import: "+err.Error())
		return
	}
	done(w, r, "/import", "Importing everything. It runs in the background.")
}
