package web

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

func (s *Server) routesPeople(admin *routeMux) {
	admin.HandleFunc("POST /settings/people", s.peopleSave)
	admin.HandleFunc("POST /settings/people/combine", s.peopleCombine)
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
	return M{"Same": s.eng.SamePeople(ctx), "List": people, "Shown": shown, "Hidden": hidden, "Set": s.eng.PeopleSettings(ctx),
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
	names, choices, aliases := r.PostForm["name"], r.PostForm["choice"], r.PostForm["alias"]
	// Names chosen for people not on this form (someone with no history any
	// more) are kept.
	set.Names = s.eng.PeopleSettings(ctx).Names
	if set.Names == nil {
		set.Names = map[string]string{}
	}
	real := map[string]bool{}
	for _, n := range names {
		real[strings.ToLower(strings.TrimSpace(n))] = true
	}
	for i, n := range names {
		key := strings.ToLower(strings.TrimSpace(n))
		if key == "" {
			continue
		}
		if i < len(choices) {
			switch choices[i] {
			case "show":
				set.Show = append(set.Show, n)
			case "hide":
				set.Hide = append(set.Hide, n)
			}
		}
		if i < len(aliases) {
			a := strings.Join(strings.Fields(aliases[i]), " ")
			if len([]rune(a)) > 40 {
				a = string([]rune(a)[:40])
			}
			if a == "" || strings.EqualFold(a, n) {
				delete(set.Names, key)
			} else {
				set.Names[key] = a
			}
		}
	}
	// Two people must not end up looking like the same person.
	taken := map[string]string{}
	for key, a := range set.Names {
		la := strings.ToLower(a)
		if real[la] && la != key {
			s.flash(w, r, "/settings#people", "Not saved: \""+a+"\" is another person's own name. Pick a different name to show.")
			return
		}
		if other, dup := taken[la]; dup && other != key {
			s.flash(w, r, "/settings#people", "Not saved: two people would both be shown as \""+a+"\". Give each a different name.")
			return
		}
		taken[la] = key
	}
	if err := s.eng.SetPeopleSettings(ctx, set); err != nil {
		s.fail(w, err)
		return
	}
	setDisplayNames(set.Names)
	s.log.Info("people settings changed", "always_shown", len(set.Show), "hidden", len(set.Hide), "everyone", set.ShowEveryone)
	d := s.peopleData(r, false)
	shown, hidden := d["Shown"].(int), d["Hidden"].(int)
	s.flash(w, r, "/settings#people", "Saved. "+strconv.Itoa(shown)+plural(shown, " person is", " people are")+" shown and "+
		strconv.Itoa(hidden)+plural(hidden, " is", " are")+" hidden. Nobody's history was changed.")
}

// displayNames is the name chosen for each person, by their own name in lower
// case. Templates read it through the "person" helper.
var displayNames atomic.Pointer[map[string]string]

func setDisplayNames(m map[string]string) { displayNames.Store(&m) }

// personName is the name to show for a person: the one chosen for them on
// Settings, or their own.
func personName(name string) string {
	if name == noPlexUser {
		return "You"
	}
	if m := displayNames.Load(); m != nil {
		if a := (*m)[strings.ToLower(name)]; a != "" {
			return a
		}
	}
	return name
}

// shownName is a chosen name: name is the person's own name in lower case.
type shownName struct {
	Name    string `json:"name"`
	Display string `json:"display"`
}

// shownNames is every chosen name, for the apps and Frontarr to show names
// that aren't in a list of people (someone hidden, a playlist owner). It is a
// list, not a map, so the apps' JSON decoders never change the names.
func shownNames() []shownName {
	out := []shownName{}
	if m := displayNames.Load(); m != nil {
		for k, v := range *m {
			out = append(out, shownName{k, v})
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}

// peopleNames does the same for a list written as "a, b, c".
func peopleNames(list string) string {
	parts := strings.Split(list, ",")
	for i, p := range parts {
		parts[i] = personName(strings.TrimSpace(p))
	}
	return strings.Join(parts, ", ")
}

// peopleCombine folds the second name of a person into the first, for pairs
// Plex says are one account. With all=1 it does every such pair.
func (s *Server) peopleCombine(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/settings#people", "Could not read the form.")
		return
	}
	var todo []core.SamePerson
	for _, p := range s.eng.SamePeople(ctx) {
		if r.PostForm.Get("all") == "1" || (strings.EqualFold(p.Keep, r.PostForm.Get("keep")) && strings.EqualFold(p.Other, r.PostForm.Get("other"))) {
			todo = append(todo, p)
		}
	}
	if len(todo) == 0 {
		s.flash(w, r, "/settings#people", "Nothing to combine: Plex doesn't list those two names as one person.")
		return
	}
	var done []string
	var dups int64
	for _, p := range todo {
		res, err := s.eng.CombinePeople(ctx, p.Keep, p.Other)
		if err != nil {
			s.flash(w, r, "/settings#people", "Stopped at "+p.Other+": "+err.Error()+". Anything listed before it was combined.")
			return
		}
		dups += res.Duplicates
		done = append(done, p.Other+" into "+p.Keep)
	}
	s.flash(w, r, "/settings#people", "Combined "+strings.Join(done, ", ")+". "+strconv.FormatInt(dups, 10)+" plays recorded twice were removed. New plays under the old names are recorded under the kept ones.")
}
