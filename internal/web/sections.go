package web

// Sections: anyone can hide whole parts of the site they don't use, such as
// Games or Comics, on the Appearance page. The choice is part of their look
// (Theme.Hidden), so it follows their sign-in, the "everyone" box makes it
// the site's default, and it travels in theme files.
//
// Hiding only takes things off the screen: the menu, Home cards, search,
// shortcuts and links elsewhere. The data stays, background syncs keep
// running, and a hidden section's page still opens from its address, with a
// note saying how to show it again. The apps read the same list from
// GET /api/sections (and every page's JSON), and hide the same tabs.

import (
	"context"
	"net/http"
)

// section is one part of the site that can be hidden. Key is also the page's
// Nav value, so layout.html can tell a hidden section's own pages.
type section struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

// sections is every hideable section, in menu order. Home and History
// always stay.
var sections = []section{
	{"watchlist", "Watchlist", "/watchlist"},
	{"calendar", "Calendar", "/calendar"},
	{"recs", "For you", "/recs"},
	{"streaming", "Streaming", "/streaming"},
	{"library", "Library", "/library"},
	{"books", "Books", "/books"},
	{"games", "Games", "/games"},
	{"comics", "Comics", "/comics"},
	{"requests", "Requests", "/requests"},
}

// cleanHidden keeps only known section keys, once each, in menu order.
// nil means nothing is hidden.
func cleanHidden(keys []string) []string {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	var out []string
	for _, sec := range sections {
		if want[sec.Key] {
			out = append(out, sec.Key)
		}
	}
	return out
}

// hideSet is a hidden list as a lookup. It is never nil, so templates can
// ask .Hide.games safely.
func hideSet(keys []string) map[string]bool {
	m := make(map[string]bool, len(sections))
	for _, k := range cleanHidden(keys) {
		m[k] = true
	}
	return m
}

// hiddenFor is what one person has hidden: their own look's list, or the
// site's when they have no look of their own.
func (s *Server) hiddenFor(ctx context.Context, user string) map[string]bool {
	t, _, _ := s.themeFor(ctx, user)
	return s.withDenied(ctx, user, hideSet(t.Hidden))
}

// withDenied adds the sections the person may not use: those are hidden
// for them everywhere, and they can't show them again.
func (s *Server) withDenied(ctx context.Context, user string, h map[string]bool) map[string]bool {
	if user == "" {
		return h
	}
	p := s.permsFor(ctx, user)
	for _, sec := range sections {
		if !p.can(sec.Key) {
			h[sec.Key] = true
		}
	}
	return h
}

// dropDenied takes the sections the person may not use out of their own
// hidden list: they aren't shown those boxes, and if they are allowed one
// later it should appear rather than stay hidden by a choice they never made.
func (s *Server) dropDenied(ctx context.Context, user string, list []string) []string {
	if user == "" {
		return list
	}
	p := s.permsFor(ctx, user)
	var out []string
	for _, k := range list {
		if p.can(k) {
			out = append(out, k)
		}
	}
	return out
}

// allowedSections leaves out the sections the person may not use, for the
// show and hide choices.
func (s *Server) allowedSections(ctx context.Context, user string, in []themeSection) []themeSection {
	if user == "" {
		return in
	}
	p := s.permsFor(ctx, user)
	var out []themeSection
	for _, ts := range in {
		if p.can(ts.Key) {
			out = append(out, ts)
		}
	}
	return out
}

// hidden is what the person making this request has hidden.
func (s *Server) hidden(r *http.Request) map[string]bool {
	return s.hiddenFor(r.Context(), currentAuth(r).User)
}

// sectionHidden says whether the person making this request hid a section.
func (s *Server) sectionHidden(r *http.Request, key string) bool {
	return s.hidden(r)[key]
}

// hiddenList is a hide set as a list in menu order, never nil (so JSON
// sends [] rather than null).
func hiddenList(h map[string]bool) []string {
	out := []string{}
	for _, sec := range sections {
		if h[sec.Key] {
			out = append(out, sec.Key)
		}
	}
	return out
}

// shelfKindHidden says whether a book, audiobook, game or comic belongs to a
// hidden section.
func shelfKindHidden(h map[string]bool, kind string) bool {
	switch kind {
	case "book", "audiobook":
		return h["books"]
	case "game":
		return h["games"]
	case "comic":
		return h["comics"]
	}
	return false
}

// homeCardHidden says whether a Home card shows only things from hidden
// sections, so it leaves Home and the Add a card gallery.
func homeCardHidden(h map[string]bool, id string) bool {
	switch id {
	case "pick":
		return h["watchlist"]
	case "week":
		return h["calendar"]
	case "foryou":
		return h["recs"]
	case "added":
		return h["library"]
	case "shelf", "shelfrecent":
		return h["books"] && h["games"]
	}
	return false
}

// visibleHome drops the cards of hidden sections.
func visibleHome(layout []HomeSection, h map[string]bool) []HomeSection {
	out := make([]HomeSection, 0, len(layout))
	for _, c := range layout {
		if homeCardHidden(h, c.ID) {
			continue
		}
		// With one of books and games hidden, the shared cards name the other.
		switch {
		case c.ID == "shelf" && h["books"]:
			c.Title, c.Desc = "Games totals", "Games played."
		case c.ID == "shelf" && h["games"]:
			c.Title, c.Desc = "Books totals", "Books read and listened to."
		case c.ID == "shelfrecent" && h["books"]:
			c.Title, c.Desc = "Recently played", "The latest games."
		case c.ID == "shelfrecent" && h["games"]:
			c.Title, c.Desc = "Recently read", "The latest books."
		}
		out = append(out, c)
	}
	return out
}

// apiSections is the apps' view of the setting: what is hidden for the
// signed-in person, and every section with its place on the website.
func (s *Server) apiSections(w http.ResponseWriter, r *http.Request) {
	h := s.hidden(r)
	type row struct {
		section
		Hidden bool `json:"hidden"`
	}
	all := make([]row, 0, len(sections))
	for _, sec := range sections {
		all = append(all, row{sec, h[sec.Key]})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"hidden": hiddenList(h), "sections": all})
}

// themeSections is the Sections group on the Appearance page.
type themeSection struct {
	section
	Shown bool
}

func themeSections(t Theme) []themeSection {
	h := hideSet(t.Hidden)
	out := make([]themeSection, 0, len(sections))
	for _, sec := range sections {
		out = append(out, themeSection{sec, !h[sec.Key]})
	}
	return out
}

// hiddenFromForm reads the Sections tick boxes ("show", one per section
// left on). The boxes are read only when the form says it has them
// (sections_form=1), so any other post can never hide everything by leaving
// them out. ok is false when the form had no Sections group.
func hiddenFromForm(r *http.Request) (hidden []string, ok bool) {
	if r.FormValue("sections_form") != "1" {
		return nil, false
	}
	show := map[string]bool{}
	for _, v := range r.Form["show"] { // includes multipart fields once parsed
		show[v] = true
	}
	for _, sec := range sections {
		if !show[sec.Key] {
			hidden = append(hidden, sec.Key)
		}
	}
	return hidden, true
}

// sectionLabel is a section's name, or "" for anything else (Home, History,
// Settings pages).
func sectionLabel(key string) string {
	for _, sec := range sections {
		if sec.Key == key {
			return sec.Label
		}
	}
	return ""
}

// sectionsSave changes what is hidden from any page: one section
// (key=games&hide=1, or hide=0 to show it), or the whole set from tick
// boxes (sections_form=1 with a "show" value for each one left on). It
// saves to the same place as the Appearance page: the person's own look, or
// the site's when sign-in is off. Apps and the page's script ask for JSON
// and get the new list; a plain form goes back to the page it came from.
func (s *Server) sectionsSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	user := currentAuth(r).User
	own := user != "" && s.authEnabled(ctx)
	if !own {
		user = ""
	}
	t, siteCSS, _ := s.themeFor(ctx, user)
	if h, ok := hiddenFromForm(r); ok {
		t.Hidden = s.dropDenied(ctx, user, cleanHidden(h))
	} else if key := r.FormValue("key"); sectionLabel(key) != "" {
		h := hideSet(t.Hidden)
		h[key] = r.FormValue("hide") != "0"
		t.Hidden = hiddenList(h)
	} else {
		http.Error(w, "unknown section", http.StatusBadRequest)
		return
	}
	t = t.normalize()
	var err error
	if own {
		err = s.saveUserTheme(ctx, user, t)
	} else {
		userCSS := ""
		if u := currentAuth(r).User; u != "" {
			userCSS, _ = s.st.GetKV(ctx, userCSSKey(u))
		}
		err = s.saveTheme(ctx, t, siteCSS, currentAuth(r).User, userCSS)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	list := hiddenList(hideSet(t.Hidden))
	if wantsJSON(r) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, M{"hidden": list})
		return
	}
	back(w, r, backTo(r, "/"))
}
