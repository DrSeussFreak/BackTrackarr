package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
)

// Routes behind the apps' native stand-ins for buttons the website runs with
// scripts (see blocks_actions.go). The website keeps using its own scripts.
func (s *Server) routesAppActions(admin *http.ServeMux) {
	admin.HandleFunc("POST /appearance/look", s.appearanceLook)
	admin.HandleFunc("GET /appearance/export", s.appearanceExport)
	admin.HandleFunc("GET /home/customize", s.homeCustomize)
	admin.HandleFunc("POST /home/card", s.homeCard)
}

// refuse says why nothing changed: the apps get it as a problem to show,
// the browser as a flash.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, to, msg string) {
	if appWants(r) {
		answerJSON(w, M{"ok": false, "message": msg})
		return
	}
	s.flash(w, r, to, msg)
}

// appearanceLook saves a ready-made theme, the standard look, or a theme
// file, straight away (the apps can't preview). The site name and the
// sections shown stay, and custom CSS is untouched.
func (s *Server) appearanceLook(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4*maxCustomCSS+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil && err != http.ErrNotMultipart {
		s.refuse(w, r, "/appearance", "That was too big to load.")
		return
	}
	ctx := r.Context()
	user := currentAuth(r).User
	cur, siteCSS, _ := s.themeFor(ctx, user)
	var t Theme
	msg := ""
	keep := true // keep the site name and sections
	switch {
	case r.FormValue("preset") != "":
		ps := themePresets()
		i, err := strconv.Atoi(r.FormValue("preset"))
		if err != nil || i < 0 || i >= len(ps) {
			s.refuse(w, r, "/appearance", "That theme isn't there any more. Reload the page.")
			return
		}
		t = ps[i]
		msg = "Now using " + t.Name + "."
	case r.FormValue("reset") != "":
		t = defaultTheme()
		msg = "Back to the standard look."
	default:
		f, hdr, err := r.FormFile("theme")
		if err != nil {
			s.refuse(w, r, "/appearance", "Choose a theme file first.")
			return
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, 64<<10))
		if err != nil || json.Unmarshal(raw, &t) != nil {
			s.refuse(w, r, "/appearance", "That file isn't a BackTrackarr theme.")
			return
		}
		keep = false
		msg = "Loaded " + hdr.Filename + "."
	}
	if keep || t.Title == "" {
		t.Title = cur.Title
	}
	if keep || t.Hidden == nil {
		t.Hidden = cur.Hidden
	}
	// With sign-in off there is only one look, so it is everyone's.
	if user == "" || !s.authEnabled(ctx) {
		userCSS := ""
		if user != "" {
			userCSS, _ = s.st.GetKV(ctx, userCSSKey(user))
		}
		if err := s.saveTheme(ctx, t, siteCSS, user, userCSS); err != nil {
			s.fail(w, err)
			return
		}
	}
	if user != "" {
		if err := s.saveUserTheme(ctx, user, t); err != nil {
			s.fail(w, err)
			return
		}
	}
	s.flash(w, r, "/appearance", msg)
}

// appearanceExport downloads the saved look as a theme file.
func (s *Server) appearanceExport(w http.ResponseWriter, r *http.Request) {
	t, _, _ := s.themeFor(r.Context(), currentAuth(r).User)
	raw, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="backtrackarr-theme.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(append(raw, '\n'))
}

// homeCustomize lists Home's cards for the apps, each with buttons to move,
// remove or add it. The website arranges them on Home itself.
func (s *Server) homeCustomize(w http.ResponseWriter, r *http.Request) {
	if !appWants(r) && !wantsBlocks(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	writeBlocks(w, "Home cards", homeCardBlocks(s.homeLayout(r.Context(), s.homeOwner(r)), s.homeOwner(r) != ""))
}

func homeCardBlocks(layout []HomeSection, own bool) []Block {
	note := "The cards on the website's Home, top to bottom. Changes save at once."
	if own {
		note += " This is your own Home: it follows your sign-in."
	}
	out := []Block{{T: "h", Level: 1, Text: "Home cards"}, {T: "p", Cls: "muted small", Runs: []Run{{Text: note, Cls: "muted small"}}}}
	act := func(h HomeSection, kids ...Block) Block {
		return postForm("/home/card", append([]Block{hidden("id", h.ID)}, kids...)...)
	}
	btn := func(text, do string) Block {
		return Block{T: "button", Text: text, Style: "ghost", Name: "do", Value: do}
	}
	var off []HomeSection
	for _, h := range layout {
		if h.Hidden {
			off = append(off, h)
			continue
		}
		size := btn("Make wide", "wide")
		if h.Wide {
			size = btn("Make narrow", "narrow")
		}
		out = append(out, Block{T: "panel", Children: []Block{
			{T: "h", Level: 2, Text: h.Title},
			{T: "p", Cls: "muted small", Runs: []Run{{Text: h.Desc, Cls: "muted small"}}},
			act(h, btn("↑ Up", "up"), btn("↓ Down", "down"), size, Block{T: "button", Text: "Remove", Style: "ghost", Name: "do", Value: "hide"}),
		}})
	}
	if len(off) > 0 {
		out = append(out, Block{T: "h", Level: 2, Text: "Cards you can add"})
		for _, h := range off {
			out = append(out, Block{T: "panel", Children: []Block{
				{T: "h", Level: 3, Text: h.Title},
				{T: "p", Cls: "muted small", Runs: []Run{{Text: h.Desc, Cls: "muted small"}}},
				act(h, Block{T: "button", Text: "＋ Add", Name: "do", Value: "show"}),
			}})
		}
	}
	return append(out, postForm("/home/layout/reset", Block{T: "button", Text: "Back to the standard cards", Style: "ghost",
		Confirm: "Put Home back to the standard cards?"}))
}

// homeCard moves, resizes, removes or adds one card on Home.
func (s *Server) homeCard(w http.ResponseWriter, r *http.Request) {
	owner := s.homeOwner(r)
	layout := s.homeLayout(r.Context(), owner)
	i := -1
	for k, h := range layout {
		if h.ID == r.FormValue("id") {
			i = k
		}
	}
	if i < 0 {
		s.refuse(w, r, "/home/customize", "That card isn't there any more.")
		return
	}
	h := &layout[i]
	msg := ""
	// The neighbour to swap with is the next shown card, skipping removed ones.
	swap := func(step int) bool {
		for j := i + step; j >= 0 && j < len(layout); j += step {
			if !layout[j].Hidden {
				layout[i], layout[j] = layout[j], layout[i]
				return true
			}
		}
		return false
	}
	switch r.FormValue("do") {
	case "up":
		msg = "Moved " + h.Title + " up."
		if !swap(-1) {
			msg = h.Title + " is already at the top."
		}
	case "down":
		msg = "Moved " + h.Title + " down."
		if !swap(1) {
			msg = h.Title + " is already at the bottom."
		}
	case "wide", "narrow":
		h.Wide = r.FormValue("do") == "wide"
		msg = h.Title + " is " + r.FormValue("do") + " now."
	case "hide":
		h.Hidden = true
		msg = "Removed " + h.Title + ". Add it back any time."
	case "show":
		h.Hidden = false
		// Added cards go to the bottom of the shown ones.
		card := *h
		layout = append(layout[:i], layout[i+1:]...)
		at := 0
		for k, x := range layout {
			if !x.Hidden {
				at = k + 1
			}
		}
		layout = append(layout[:at], append([]HomeSection{card}, layout[at:]...)...)
		msg = "Added " + card.Title + "."
	default:
		s.refuse(w, r, "/home/customize", "Nothing to change.")
		return
	}
	raw, err := json.Marshal(layout)
	if err != nil {
		s.fail(w, err)
		return
	}
	key := homeLayoutKey
	if owner != "" {
		key = homeUserKey(owner)
	}
	if err := s.st.SetKV(r.Context(), key, string(raw)); err != nil {
		s.fail(w, err)
		return
	}
	done(w, r, "/home/customize", msg)
}
