package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

func (s *Server) routesPeople(admin *http.ServeMux) {
	admin.HandleFunc("POST /settings/people", s.peopleSave)
}

// peopleData is what the People section of Settings shows.
func (s *Server) peopleData(r *http.Request, refresh bool) M {
	ctx := r.Context()
	people, at, known, _ := s.eng.People(ctx, refresh)
	shown, hidden := 0, 0
	for _, p := range people {
		if p.Visible {
			shown++
		} else {
			hidden++
		}
	}
	checked := ""
	if known {
		checked = at.Local().Format("2006-01-02 15:04")
	}
	return M{"List": people, "Shown": shown, "Hidden": hidden, "Set": s.eng.PeopleSettings(ctx),
		"PlexKnown": known, "PlexChecked": checked, "HasPlex": s.eng.HasPlex()}
}

// peopleSave stores who is shown in the app's lists of people. It only hides
// names from the lists: nobody's history is changed or deleted.
func (s *Server) peopleSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/settings#people", "Could not read the form.")
		return
	}
	ctx := r.Context()
	if r.PostForm.Get("refresh") == "1" {
		_, _, known, _ := s.eng.People(ctx, true)
		if !known {
			s.flash(w, r, "/settings#people", "Plex didn't answer, so nobody was hidden. Check the Plex connection on Setup.")
			return
		}
		s.flash(w, r, "/settings#people", "Asked Plex again who has access.")
		return
	}
	set := core.PeopleSettings{ShowEveryone: r.PostForm.Get("show_everyone") == "1", RecentDays: 90}
	if n, err := strconv.Atoi(r.PostForm.Get("recent_days")); err == nil && n >= 0 {
		set.RecentDays = n
	}
	names, choices := r.PostForm["name"], r.PostForm["choice"]
	for i, n := range names {
		if i >= len(choices) || strings.TrimSpace(n) == "" {
			continue
		}
		switch choices[i] {
		case "show":
			set.Show = append(set.Show, n)
		case "hide":
			set.Hide = append(set.Hide, n)
		}
	}
	if err := s.eng.SetPeopleSettings(ctx, set); err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("people settings changed", "always_shown", len(set.Show), "hidden", len(set.Hide), "everyone", set.ShowEveryone)
	d := s.peopleData(r, false)
	shown, hidden := d["Shown"].(int), d["Hidden"].(int)
	s.flash(w, r, "/settings#people", "Saved. "+strconv.Itoa(shown)+plural(shown, " person is", " people are")+" shown and "+
		strconv.Itoa(hidden)+plural(hidden, " is", " are")+" hidden. Nobody's history was changed.")
}
