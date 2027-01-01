package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func (s *Server) routesRecs(admin *routeMux) {
	admin.HandleFunc("GET /recs", s.recsPage)
	admin.HandleFunc("POST /recs", s.recsRun)
	admin.HandleFunc("POST /recs/{id}/arr", s.recToArr)
	admin.HandleFunc("POST /recs/{id}/ignore", s.recIgnore)
	admin.HandleFunc("POST /recs/{id}/watched", s.recWatched)
	admin.HandleFunc("POST /recs/unignore", s.recUnignore)
	admin.HandleFunc("POST /recs/bulk", s.recBulk)
	admin.HandleFunc("POST /recs/defaults", s.recDefaults)
}

// A person's page keeps at least this many titles; ignoring below it asks for more.
const recTopUpBelow = 5

// modelPicker is one service's model drop-down.
type modelPicker struct {
	Provider, Label string
	Choice          string // "" = automatic
	Setting         string // a fixed model from Settings, if any
	InUse           string
	Auto            bool
	Models          []core.AIModel
	Recommended     string
}

type recSourceGroup struct {
	Name    string
	Sources []core.RecSource
}

// ignoredShown is how many set-aside titles the page lists at once.
const ignoredShown = 200

// recsUser is whose recommendations the page shows.
func (s *Server) recsUser(r *http.Request, users []store.NameCount) string {
	if r.URL.Query().Has("user") {
		return r.URL.Query().Get("user")
	}
	return s.defaultUser(users)
}

func recsURL(user string) string {
	return "/recs?user=" + url.QueryEscape(user)
}

// recsPerPage is how many titles one page of the list shows.
const recsPerPage = 50

// recRow is one title on the list, with where it can be added.
type recRow struct {
	store.Rec
	Instances []string // the default one first
}

// recView is how the list is filtered and sorted, kept in the address.
type recView struct {
	User, Kind, Where, Sort string
	Page                    int
}

func (v recView) url(page int) string {
	q := url.Values{"user": {v.User}}
	for k, val := range map[string]string{"kind": v.Kind, "where": v.Where, "sort": v.Sort} {
		if val != "" {
			q.Set(k, val)
		}
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	return "/recs?" + q.Encode() + "#list"
}

func pick(v string, allowed ...string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return ""
}

func (s *Server) recsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tm := newSteps()
	users, _ := s.visibleUsers(ctx)
	user := s.recsUser(r, users)
	tm.mark("users")
	q := r.URL.Query()
	view := recView{User: user, Kind: pick(q.Get("kind"), "movie", "show"), Where: pick(q.Get("where"), "plex", "notplex", "mine"),
		Sort: pick(q.Get("sort"), "rating", "year", "title")}
	view.Page, _ = strconv.Atoi(q.Get("page"))
	list, err := s.eng.RecList(ctx, user)
	if err != nil {
		s.fail(w, err)
		return
	}
	list = s.libFilterOf(r).recs(list)
	tm.mark("list")
	// Set aside is for ignored titles only; watched ones are in the history.
	// The list can run to thousands (an imported watchlist), so the page
	// shows the latest ones, or those matching a search. Only a search reads
	// them all.
	ignored, ignoredTotal, err := s.st.IgnoredLatest(ctx, user, ignoredShown)
	if err != nil {
		s.fail(w, err)
		return
	}
	find := strings.ToLower(strings.TrimSpace(q.Get("ignored")))
	if find != "" {
		aside, err := s.st.IgnoredRecs(ctx, user)
		if err != nil {
			s.fail(w, err)
			return
		}
		ignored = nil
		for _, a := range aside {
			if !a.Watched && len(ignored) < ignoredShown && strings.Contains(strings.ToLower(a.Title), find) {
				ignored = append(ignored, a)
			}
		}
	}
	tm.mark("ignored")
	runs, err := s.st.RecentRecRuns(ctx, user, 8)
	if err != nil {
		s.fail(w, err)
		return
	}
	tm.mark("runs")
	var last int64
	var problem *store.RecRun // the newest request, if it failed
	if len(runs) > 0 {
		last = runs[0].CreatedAt
		if runs[0].Error != "" {
			problem = runs[0]
		}
	}
	var hasClaude, hasGemini, hasOpenAI bool
	var order []string
	for _, p := range s.eng.AIProviders() {
		hasClaude = hasClaude || p == "claude"
		hasGemini = hasGemini || p == "gemini"
		hasOpenAI = hasOpenAI || p == "openai"
		order = append(order, core.AIName(p))
	}
	total := len(list)
	shown := s.recsShown(list, view.Kind, view.Where, view.Sort)
	pages := max((len(shown)+recsPerPage-1)/recsPerPage, 1)
	view.Page = min(max(view.Page, 1), pages)
	from := (view.Page - 1) * recsPerPage
	inst := map[string][]string{"movie": s.eng.ArrFor(ctx, "movie"), "show": s.eng.ArrFor(ctx, "show")}
	var rows []recRow
	for _, c := range shown[from:min(from+recsPerPage, len(shown))] {
		rows = append(rows, recRow{Rec: c, Instances: inst[c.Kind]})
	}

	var groups []recSourceGroup
	checked := 0
	sources := s.eng.RecSources(ctx, user)
	for _, src := range sources {
		if len(groups) == 0 || groups[len(groups)-1].Name != src.Group {
			groups = append(groups, recSourceGroup{Name: src.Group})
		}
		g := &groups[len(groups)-1]
		g.Sources = append(g.Sources, src)
		if src.Checked {
			checked++
		}
	}

	var pickers []modelPicker
	for _, p := range s.eng.AIProviders() {
		mp := modelPicker{Provider: p, Label: core.AIName(p),
			Choice: s.eng.AIModelChoice(ctx, p), Models: s.eng.AIModels(ctx, p)}
		mp.InUse, mp.Auto = s.eng.AIModelInUse(ctx, p)
		setting := map[string]string{"claude": s.cfg.AnthropicModel, "gemini": s.cfg.GeminiModel, "openai": s.cfg.OpenAIModel}[p]
		mp.Setting = core.ListedModel(setting, mp.Models)
		mp.Recommended = core.RecommendedModel(p, mp.Models)
		// A choice that's no longer listed shows as the default, which is what's used.
		mp.Choice = core.ListedModel(mp.Choice, mp.Models)
		if len(mp.Models) == 0 && mp.Choice != "" { // no list yet: keep it
			mp.Models = []core.AIModel{{ID: mp.Choice, Name: mp.Choice}}
		}
		pickers = append(pickers, mp)
	}
	every := s.eng.RecRefreshEvery()
	data := M{"Title": "Recommendations", "Nav": "recs", "Users": users, "User": user,
		"Providers": s.eng.AIProviders(), "HasSeerr": s.cfg.SeerrURL != "" && s.cfg.SeerrKey != "", "HasFrontarr": s.frontarrAddr() != "", "Cfg": s.cfg,
		"Jobs": s.eng.Jobs.List(), "Refresh": s.eng.Jobs.AnyRunning(), "Flash": takeFlash(w, r),
		"SourceGroups": groups, "SourcesChecked": checked, "SourcesTotal": len(sources), "Ignored": ignored, "IgnoredTotal": ignoredTotal, "IgnoredFind": find, "IgnoredShown": ignoredShown,
		"Pickers": pickers, "HasClaude": hasClaude, "HasGemini": hasGemini, "HasOpenAI": hasOpenAI, "OrderLabel": strings.Join(order, ", "), "LastRun": last, "RefreshHours": int(every.Hours()),
		"Recs": rows, "Total": total, "Matching": len(shown), "From": from + 1, "To": from + len(rows), "View": view, "Pages": pages,
		"MovieTo": inst["movie"], "ShowTo": inst["show"], "Runs": runs, "Problem": problem,
		"HasOMDb": s.cfg.OMDBKey != "", "HasTMDB": s.cfg.TMDBKey != "", "RecMax": core.RecMax,
		"LastCount": s.eng.LastRecCount(ctx, user), "PerRequest": core.RecRequestsFor(20),
		// Copied out of Cfg for the apps, which never get Cfg itself.
		"AIIncludeAdult": s.cfg.AIIncludeAdult, "MyServices": s.cfg.MyServices}
	if view.Page > 1 {
		data["PrevURL"] = view.url(view.Page - 1)
	}
	if view.Page < pages {
		data["NextURL"] = view.url(view.Page + 1)
	}
	if last > 0 && every > 0 {
		data["NextRun"] = time.Unix(last, 0).Add(every).Unix()
		if at := s.eng.RecRetryAt(ctx, user); at != 0 && at < data["NextRun"].(int64) {
			data["NextRun"], data["RetryAt"] = at, at // the last automatic run got nothing: sooner
		}
	}
	tm.mark("rest")
	tm.header(w)
	s.render(w, "recs", data)
}

func (s *Server) recsRun(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/recs", "Couldn't read the form.")
		return
	}
	n, _ := strconv.Atoi(r.FormValue("count"))
	user := r.FormValue("user")
	req := core.RecRequest{User: user, Provider: r.FormValue("provider"), Kind: r.FormValue("kind"), Count: n,
		IncludeAdult: r.FormValue("adult") == "1", Note: r.FormValue("note"), OnlyMine: r.FormValue("mine") == "1",
		ClaudeModel: cleanModel(r.FormValue("claude_model")), GeminiModel: cleanModel(r.FormValue("gemini_model")), OpenAIModel: cleanModel(r.FormValue("openai_model")),
		AllowClaude: r.FormValue("allow_claude") == "1"}
	if req.Provider == "" {
		req.Provider = "auto"
	}
	for p, m := range map[string]string{"claude": req.ClaudeModel, "gemini": req.GeminiModel, "openai": req.OpenAIModel} {
		if _, sent := r.PostForm[p+"_model"]; sent {
			if err := s.eng.SetAIModelChoice(r.Context(), p, m); err != nil {
				s.fail(w, err)
				return
			}
		}
	}
	if r.PostForm.Get("src_shown") == "1" {
		if ids := r.PostForm["src"]; len(ids) > 0 {
			if err := s.eng.SaveRecSources(r.Context(), user, ids); err != nil {
				s.fail(w, err)
				return
			}
			req.Sources = ids
		} else {
			s.flash(w, r, recsURL(user), "Choose at least one source for recommendations.")
			return
		}
	}
	if err := s.eng.CheckRecRequest(req); err != nil {
		msg := err.Error()
		if errors.Is(err, core.ErrClaudeNeedsOK) {
			msg = "Nothing was sent. That choice uses Claude, which needs your OK: tick \"Allow Claude\" and press Recommend again."
		}
		s.flash(w, r, recsURL(user), msg)
		return
	}
	s.eng.Jobs.Start(s.eng.Context(), "recommendations", func(ctx context.Context, report func(string)) error {
		return s.eng.Recommend(ctx, req, report)
	})
	done(w, r, recsURL(user), "Getting recommendations. They'll show up here in a minute or two.")
}

func (s *Server) recWatched(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	rec, err := s.st.GetRec(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if rec == nil {
		http.NotFound(w, r)
		return
	}
	user, _ := s.st.RecRunUser(ctx, rec.RunID)
	title, recorded, err := s.eng.RecWatched(ctx, id)
	if err != nil {
		s.flash(w, r, recsURL(user), "Couldn't mark it watched: "+err.Error())
		return
	}
	msg := "Marked " + title + " as already watched. It won't be recommended again."
	switch {
	case rec.Kind == "show":
		msg = "Recording " + title + "'s episodes as watched on their air dates. It won't be recommended again."
	case recorded:
		msg = "Added " + title + " to your history on its release date. It won't be recommended again."
	}
	if left, err := s.st.VisibleRecCount(ctx, user); err == nil && left < recTopUpBelow && s.eng.RefreshRecs(user) {
		msg += " Getting more recommendations."
	}
	s.flash(w, r, s.recBack(r, user), msg)
}

func (s *Server) recToArr(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	msg, err := s.eng.AddToArr(r.Context(), id, r.FormValue("instance"))
	if err != nil {
		msg = "Could not add: " + err.Error()
	}
	s.flash(w, r, s.recBack(r, r.FormValue("user")), msg)
}

// recBack returns to the page of the list the person was on.
func (s *Server) recBack(r *http.Request, user string) string {
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Path == "/recs" {
		ref.Scheme, ref.Host, ref.Fragment = "", "", "list"
		return ref.String()
	}
	return recsURL(user)
}

// recBulk acts on every ticked title: add them to the chosen instances, or
// set them aside.
func (s *Server) recBulk(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/recs", "Couldn't read the form.")
		return
	}
	user := r.PostForm.Get("user")
	backTo := s.recBack(r, user)
	var ids []int64
	for _, v := range r.PostForm["id"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && len(ids) < 500 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		s.flash(w, r, backTo, "Tick at least one title first.")
		return
	}
	movieTo, showTo := r.PostForm.Get("movie_instance"), r.PostForm.Get("show_instance")
	s.saveArrDefaults(ctx, movieTo, showTo)
	switch r.PostForm.Get("do") {
	case "add":
		s.eng.Jobs.Start(s.eng.Context(), "add to library", func(ctx context.Context, report func(string)) error {
			sum, err := s.eng.AddRecsToArr(ctx, ids, movieTo, showTo, report)
			if err == nil {
				report(sum)
			}
			return err
		})
		s.flash(w, r, backTo, "Adding "+strconv.Itoa(len(ids))+" titles. Progress shows above the list.")
	case "ignore", "watched":
		done := 0
		for _, id := range ids {
			rec, err := s.st.GetRec(ctx, id)
			if err != nil || rec == nil {
				continue
			}
			if r.PostForm.Get("do") == "watched" {
				if _, _, err := s.eng.RecWatched(ctx, id); err == nil {
					done++
				}
				continue
			}
			if owner, err := s.st.RecRunUser(ctx, rec.RunID); err == nil && s.st.IgnoreRec(ctx, owner, rec.Kind, rec.Title, rec.Year) == nil {
				done++
			}
		}
		msg := "Ignored " + strconv.Itoa(done) + plural(done, " title. It", " titles. They") + " won't be recommended again."
		if r.PostForm.Get("do") == "watched" {
			msg = "Added " + strconv.Itoa(done) + plural(done, " title to your history on its release date. It", " titles to your history on their release dates. They") + " won't be recommended again."
		}
		s.flash(w, r, backTo, msg)
	default:
		s.flash(w, r, backTo, "Choose what to do with the ticked titles.")
	}
}

func (s *Server) saveArrDefaults(ctx context.Context, movieTo, showTo string) {
	if movieTo != "" {
		_ = s.eng.SetArrDefault(ctx, "movie", movieTo)
	}
	if showTo != "" {
		_ = s.eng.SetArrDefault(ctx, "show", showTo)
	}
}

// recDefaults saves where movies and shows are added by default.
func (s *Server) recDefaults(w http.ResponseWriter, r *http.Request) {
	s.saveArrDefaults(r.Context(), r.FormValue("movie_instance"), r.FormValue("show_instance"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) recIgnore(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	rec, err := s.st.GetRec(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if rec == nil {
		http.NotFound(w, r)
		return
	}
	user, err := s.st.RecRunUser(ctx, rec.RunID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.st.IgnoreRec(ctx, user, rec.Kind, rec.Title, rec.Year); err != nil {
		s.fail(w, err)
		return
	}
	msg := "Ignored " + rec.Title + ". It won't be recommended again."
	if left, err := s.st.VisibleRecCount(ctx, user); err == nil && left < recTopUpBelow && s.eng.RefreshRecs(user) {
		msg += " Getting more recommendations."
	}
	s.flash(w, r, s.recBack(r, user), msg)
}

func (s *Server) recUnignore(w http.ResponseWriter, r *http.Request) {
	user, kind, norm := r.FormValue("user"), r.FormValue("kind"), r.FormValue("norm")
	if err := s.st.UnignoreRec(r.Context(), user, kind, norm); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, recsURL(user)+"#ignored", "Restored. It can be recommended again.")
}

// cleanModel keeps a model id to the characters real ids use.
func cleanModel(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 80 {
		return ""
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_') {
			return ""
		}
	}
	return v
}

// ---------- where-to-watch badges ----------

type badgeSet struct {
	Show []string
	More []string
}

// splitBadges puts the person's own services first and tucks the rest away.
func (s *Server) splitBadges(providers []string) badgeSet {
	var b badgeSet
	for _, p := range providers {
		if s.eng.IsMyService(p) {
			b.Show = append(b.Show, p)
		} else {
			b.More = append(b.More, p)
		}
	}
	if len(b.Show) == 0 { // no services chosen: show the first few
		n := min(len(b.More), 4)
		b.Show, b.More = b.More[:n], b.More[n:]
	}
	return b
}

// Search pages that take the title in the address. Anything not listed opens
// JustWatch, which links on to the service.
var watchSearch = []struct{ match, url string }{
	{"youtube tv", "https://tv.youtube.com/search?q="},
	{"youtube", "https://www.youtube.com/results?search_query="},
	{"netflix", "https://www.netflix.com/search?q="},
	{"amazon", "https://www.amazon.com/s?i=instant-video&k="},
	{"prime video", "https://www.amazon.com/s?i=instant-video&k="},
	{"hulu", "https://www.hulu.com/search?q="},
	{"tubi", "https://tubitv.com/search/"},
	{"apple tv", "https://tv.apple.com/search?term="},
	{"plex", "https://watch.plex.tv/search?q="},
	{"hoopla", "https://www.hoopladigital.com/search?q="},
	{"kanopy", "https://www.kanopy.com/search?query="},
	{"crunchyroll", "https://www.crunchyroll.com/search?q="},
	{"roku", "https://therokuchannel.roku.com/search/"},
	{"fandango", "https://athome.fandango.com/content/browse/search?searchString="},
}

// watchLink is where a where-to-watch badge goes.
func (s *Server) watchLink(provider, title string) string {
	p := strings.ToLower(provider)
	for _, w := range watchSearch {
		if strings.Contains(p, w.match) {
			if strings.HasSuffix(w.url, "/") {
				return w.url + url.PathEscape(title)
			}
			return w.url + url.QueryEscape(title)
		}
	}
	region := strings.ToLower(s.cfg.StreamingRegion)
	if len(region) != 2 {
		region = "us"
	}
	return "https://www.justwatch.com/" + region + "/search?q=" + url.QueryEscape(title)
}

// recsShown narrows For you to a kind (movie, show) and a place (plex,
// notplex, or mine: in Plex or on one of your streaming services), then
// sorts it (rating, year, title; the list arrives newest first). The page
// and /api/recs share it, so the apps offer the same choices.
func (s *Server) recsShown(list []store.Rec, kind, where, by string) []store.Rec {
	shown := list[:0:0]
	for _, c := range list {
		if kind != "" && c.Kind != kind {
			continue
		}
		switch where {
		case "plex":
			if !c.InPlex {
				continue
			}
		case "notplex":
			if c.InPlex {
				continue
			}
		case "mine":
			mine := c.InPlex
			for _, p := range c.Providers {
				mine = mine || s.eng.IsMyService(p)
			}
			if !mine {
				continue
			}
		}
		shown = append(shown, c)
	}
	switch by {
	case "rating":
		sort.SliceStable(shown, func(i, j int) bool { return shown[i].Rating() > shown[j].Rating() })
	case "year":
		sort.SliceStable(shown, func(i, j int) bool { return shown[i].Year > shown[j].Year })
	case "title":
		sort.SliceStable(shown, func(i, j int) bool { return strings.ToLower(shown[i].Title) < strings.ToLower(shown[j].Title) })
	}
	return shown
}
