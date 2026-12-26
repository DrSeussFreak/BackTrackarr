package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Every title is a link: a show opens the show, a season its season, an
// episode or movie its own page. Each page shows when it was watched and
// offers Mark as watched.

func (s *Server) routesTitles(admin *routeMux) {
	admin.HandleFunc("GET /show", s.showPage)
	admin.HandleFunc("GET /title/{id}", s.titlePage)
	admin.HandleFunc("GET /find", s.findTitle)
	admin.HandleFunc("GET /art/{source}/{name}", s.art)
	admin.HandleFunc("GET /comics/{id}", s.comicPage)
	admin.HandleFunc("GET /item/{id}", s.shelfItemPage)
	admin.HandleFunc("GET /mark", s.markPreview)
	admin.HandleFunc("POST /mark", s.markRun)
	admin.HandleFunc("GET /unmark", s.unmarkPreview)
	admin.HandleFunc("POST /unmark", s.unmarkRun)
}

// unmarkPreview shows which plays Mark as unwatched would remove. Nothing
// changes until the person confirms.
func (s *Server) unmarkPreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := markRequest(q.Get)
	back := safeBack(q.Get("back"))
	plan, err := s.eng.PlanUnmark(r.Context(), req)
	if err != nil {
		s.flash(w, r, back, "Nothing was removed: "+err.Error()+".")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "unmark", M{"Title": "Mark as unwatched", "Nav": "history", "Plan": plan, "Req": req, "Back": back})
}

func (s *Server) unmarkRun(w http.ResponseWriter, r *http.Request) {
	req := markRequest(r.FormValue)
	back := safeBack(r.FormValue("back"))
	msg, err := s.eng.Unmark(r.Context(), req)
	if err != nil {
		msg = "Mark as unwatched didn't finish: " + err.Error() + "."
	}
	s.flash(w, r, back, msg)
}

func showURL(show string, season int) string {
	u := "/show?t=" + url.QueryEscape(show)
	if season >= 0 {
		u += "&s=" + strconv.Itoa(season)
	}
	return u
}

// titleLinks writes a title with each part linked to its page.
func titleLinks(m model.Media) template.HTML {
	esc := template.HTMLEscapeString
	link := func(href, text string) string {
		return `<a class="title" href="` + esc(href) + `">` + esc(text) + `</a>`
	}
	own := "/title/" + strconv.FormatInt(m.ID, 10)
	switch {
	case m.Kind == model.Episode && m.ShowTitle != "":
		return template.HTML(link(showURL(m.ShowTitle, -1), m.ShowTitle) + " · " +
			link(showURL(m.ShowTitle, m.Season), fmt.Sprintf("S%02d", m.Season)) + fmt.Sprintf("E%02d", m.Episode) + " · " + link(own, m.Title))
	case m.Kind == model.Movie && m.ID != 0:
		return template.HTML(link(own, m.Display()))
	}
	return template.HTML(esc(m.Display()))
}

type seasonRow struct {
	Number  int
	Total   int
	Watched int
	Plays   int
	Last    int64
}

// pickUser is whose plays a title page shows: the person chosen, everyone
// for "all", and otherwise the main user, so the ticks match what Mark as
// watched would do.
func (s *Server) pickUser(r *http.Request, def string) string {
	switch u := strings.TrimSpace(r.URL.Query().Get("user")); u {
	case "":
		return def
	case "all":
		return ""
	default:
		return u
	}
}

func (s *Server) showPage(w http.ResponseWriter, r *http.Request) {
	ctx := store.ReadEpisodesOnce(r.Context())
	show := strings.TrimSpace(r.URL.Query().Get("t"))
	if s.libFilterOf(r).show(show) {
		s.forbidTitle(w, r, "show", show)
		return
	}
	tm := newSteps()
	users, _ := s.visibleUsers(ctx)
	tm.mark("people")
	user := s.pickUser(r, s.defaultUser(users))
	eps, err := s.eng.ShowEpisodes(ctx, show, user)
	tm.mark("episodes")
	if err != nil {
		s.fail(w, err)
		return
	}
	if show == "" || len(eps) == 0 {
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "show", M{"Title": "Not found", "Nav": "history", "Missing": true, "Show": show})
		return
	}
	data := M{"Nav": "history", "Show": show, "User": user, "Users": users, "DefaultUser": s.defaultUser(users), "Flash": takeFlash(w, r),
		"Jobs": s.eng.Jobs.List(), "Refresh": s.eng.Jobs.AnyRunning(), "Now": time.Now().Format("2006-01-02T15:04")}
	data["Dropped"] = s.st.IsDropped(ctx, user, show)
	data["Ratings"], _ = s.st.ShowRatings(ctx, show)
	tm.mark("ratings")
	info := s.eng.ShowInfo(ctx, show, 0)
	tm.mark("about")
	if r.URL.Query().Get("s") == "" {
		info.AutoDelete = s.eng.TitleDelete(ctx, info)
	}
	data["Info"] = info
	data["WatchID"] = s.watchingFor(ctx, "show", show, 0)
	data["CanSearch"] = s.eng.CanSearch("show")

	if sv := r.URL.Query().Get("s"); sv != "" {
		season, _ := strconv.Atoi(sv)
		var list []core.Episode
		watched, plays := 0, 0
		for _, ep := range eps {
			if ep.Season != season {
				continue
			}
			list = append(list, ep)
			plays += ep.Plays
			if ep.Watched() {
				watched++
			}
		}
		if len(list) == 0 {
			http.Redirect(w, r, showURL(show, -1), http.StatusSeeOther)
			return
		}
		data["Title"] = fmt.Sprintf("%s, season %d", show, season)
		data["Season"], data["IsSeason"], data["Episodes"] = season, true, list
		data["Watched"], data["Total"], data["Plays"] = watched, len(list), plays
		data["Back"] = showURL(show, season)
		s.setPlezy(ctx, data, s.eng.SeasonPlex(ctx, show, season))
		tm.mark("rest")
		tm.header(w)
		s.render(w, "show", data)
		return
	}

	bySeason := map[int]*seasonRow{}
	var order []int
	watched, plays := 0, 0
	var last int64
	for _, ep := range eps {
		row := bySeason[ep.Season]
		if row == nil {
			row = &seasonRow{Number: ep.Season}
			bySeason[ep.Season] = row
			order = append(order, ep.Season)
		}
		row.Total++
		row.Plays += ep.Plays
		row.Last = max(row.Last, ep.Last)
		if ep.Watched() {
			row.Watched++
			watched++
		}
		plays += ep.Plays
		last = max(last, ep.Last)
	}
	var seasons []seasonRow
	for _, n := range order {
		seasons = append(seasons, *bySeason[n])
	}
	data["Title"] = show
	data["Seasons"], data["Watched"], data["Total"], data["Plays"], data["Last"] = seasons, watched, len(eps), plays, last
	data["Back"] = showURL(show, -1)
	s.setPlezy(ctx, data, info.Plex)
	tm.mark("rest")
	tm.header(w)
	s.render(w, "show", data)
}

func (s *Server) titlePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	m, err := s.st.GetMedia(ctx, id)
	if err == nil && s.mediaHidden(ctx, permsOf(r), id) {
		lib, _ := s.st.MediaLibraries(ctx, id)
		s.forbidden(w, r, libPrefix+lib[0])
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "title", M{"Title": "Not found", "Nav": "history", "Missing": true})
		return
	}
	users, _ := s.visibleUsers(ctx)
	user := s.pickUser(r, s.defaultUser(users))
	plays, _ := s.st.MediaPlays(ctx, id, user)
	ratings, _ := s.st.MediaRatings(ctx, id)
	var info core.TitleInfo
	switch m.Kind {
	case model.Movie:
		info = s.eng.MovieInfo(ctx, m)
		info.AutoDelete = s.eng.TitleDelete(ctx, info)
	case model.Episode:
		info = s.eng.EpisodeInfo(ctx, m)
	}
	data := M{"Title": m.Display(), "Nav": "history", "Media": m, "Plays": plays, "Ratings": ratings, "Info": info,
		"User": user, "Users": users, "DefaultUser": s.defaultUser(users), "Flash": takeFlash(w, r),
		"CanMark": m.Kind == model.Movie || m.Kind == model.Episode, "Back": "/title/" + strconv.FormatInt(id, 10),
		"Now": time.Now().Format("2006-01-02T15:04")}
	if m.Kind == model.Movie || m.Kind == model.Episode {
		s.titleWatching(ctx, data, m, user)
	}
	switch m.Kind {
	case model.Movie:
		data["CanSearch"] = s.eng.CanSearch("movie")
	case model.Episode:
		data["CanSearch"] = m.ShowTitle != "" && s.eng.CanSearch("show")
	}
	if m.Kind == model.Episode && m.ShowTitle != "" { // every page of a show can drop it
		data["DropShow"], data["Dropped"] = m.ShowTitle, s.st.IsDropped(ctx, user, m.ShowTitle)
		data["Self"] = r.URL.RequestURI() // Drop and Undrop come back here
	}
	s.setPlezy(ctx, data, info.Plex)
	s.render(w, "title", data)
}

// findTitle opens the page for a title known only by name, such as one in a
// top list.
func (s *Server) findTitle(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	title := strings.TrimSpace(q.Get("title"))
	if q.Get("kind") == "show" {
		http.Redirect(w, r, showURL(title, -1), http.StatusSeeOther)
		return
	}
	year, _ := strconv.Atoi(q.Get("year"))
	if m, ok := s.st.FindMovie(r.Context(), title, year); ok {
		http.Redirect(w, r, "/title/"+strconv.FormatInt(m.ID, 10), http.StatusSeeOther)
		return
	}
	if s.libFilterOf(r).movie(title, year) {
		s.forbidTitle(w, r, "movie", title)
		return
	}
	if id := s.eng.RecordPlexMovie(r.Context(), title, year); id > 0 { // in Plex, and nobody watched it yet
		http.Redirect(w, r, "/title/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/history?q="+url.QueryEscape(title), http.StatusSeeOther)
}

func markRequest(get func(string) string) core.MarkRequest {
	req := core.MarkRequest{Kind: get("kind"), Show: strings.TrimSpace(get("show")), User: strings.TrimSpace(get("user")), When: get("when")}
	req.MediaID, _ = strconv.ParseInt(get("id"), 10, 64)
	req.Season, _ = strconv.Atoi(get("season"))
	req.Episode, _ = strconv.Atoi(get("episode"))
	if req.When != "release" && req.When != "at" {
		req.When = "now"
	}
	if req.When == "at" {
		req.At, _ = time.ParseInLocation("2006-01-02T15:04", get("at"), time.Local)
	}
	return req
}

// safeBack keeps a return address on this site.
func safeBack(to string) string {
	if strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "//") && !strings.ContainsAny(to, "\\\r\n") {
		return to
	}
	return "/history"
}

// markPreview shows what Mark as watched would do. Nothing changes until
// the person confirms.
func (s *Server) markPreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := markRequest(q.Get)
	back := safeBack(q.Get("back"))
	plan, err := s.eng.PlanMark(r.Context(), req)
	if err != nil {
		s.flash(w, r, back, "Nothing was marked: "+err.Error()+".")
		return
	}
	when := "now"
	switch req.When {
	case "release":
		when = "on the day each one came out"
	case "at":
		when = "at " + req.At.Format("2006-01-02 15:04")
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "mark", M{"Title": "Mark as watched", "Nav": "history", "Plan": plan, "Req": req, "Back": back, "WhenText": when,
		"At": q.Get("at"), "Nothing": plan.Here == 0 && plan.Plex == 0})
}

func (s *Server) markRun(w http.ResponseWriter, r *http.Request) {
	req := markRequest(r.FormValue)
	back := safeBack(r.FormValue("back"))
	alsoPlex := r.FormValue("plex") == "1"
	if req.Kind == "movie" || req.Kind == "episode" || req.Episode > 0 {
		msg, err := s.eng.Mark(r.Context(), req, alsoPlex, func(string) {})
		if err != nil {
			msg = "Mark as watched didn't finish: " + err.Error() + "."
		}
		s.flash(w, r, back, msg)
		return
	}
	name := "mark watched: " + req.Show
	started := s.eng.Jobs.Start(s.eng.Context(), name, func(ctx context.Context, report func(string)) error {
		msg, err := s.eng.Mark(ctx, req, alsoPlex, report)
		if err == nil {
			report(msg)
		}
		return err
	})
	if !started {
		s.flash(w, r, back, "That show is already being marked.")
		return
	}
	s.flash(w, r, back, "Marking "+req.Show+" as watched. Progress shows under Jobs below.")
}

// art serves a poster. It is fetched once, then read from disk.
func (s *Server) art(w http.ResponseWriter, r *http.Request) {
	b, typ, err := s.eng.Art(r.Context(), r.PathValue("source"), r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Cache-Control", "private, max-age=604800")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(b)
}

var nameYear = regexp.MustCompile(`^(.*) \((\d{4})\)$`)

// findURL links a title known only by name, as the top lists have it
// ("Heat (1995)" for a movie).
func findURL(kind, name string) string {
	q := url.Values{"kind": {kind}, "title": {name}}
	if m := nameYear.FindStringSubmatch(name); kind == "movie" && m != nil {
		q.Set("title", m[1])
		q.Set("year", m[2])
	}
	return "/find?" + q.Encode()
}

// kindURL is the page for a title named somewhere without its own record:
// a show's page for a show (or a season or episode of one), otherwise the
// movie, found by name and year.
func kindURL(kind, title string, year int) string {
	switch strings.ToLower(kind) {
	case "show", "series", "season", "tv", "episode":
		return showURL(title, -1)
	}
	if year > 0 {
		title += " (" + strconv.Itoa(year) + ")"
	}
	return findURL("movie", title)
}

// episodeCode matches the " · S01E02" a ranked episode name ends with.
var episodeCode = regexp.MustCompile(`^(.*) · S(\d+)E\d+$`)

// rankURL is the page for a name in a ranked list: "Show · S01E02" goes to
// that season of the show, anything else to the movie.
func rankURL(name string) string {
	if m := episodeCode.FindStringSubmatch(name); m != nil {
		season, _ := strconv.Atoi(m[2])
		return showURL(m[1], season)
	}
	return findURL("movie", name)
}

type itemFact struct{ Label, Value string }

// comicPage shows one comic: its cover and details, and each time it was read.
func (s *Server) comicPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	c, reads, err := s.st.ComicByID(ctx, id)
	if err != nil || c == nil {
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "item", M{"Title": "Not found", "Nav": "comics", "Missing": true, "BackURL": "/comics", "BackText": "Back to Comics"})
		return
	}
	name := strings.TrimSpace(c.Series + " #" + c.Issue)
	var facts []itemFact
	for _, f := range []itemFact{{"Title", c.Title}, {"Variant", c.Variant}, {"Publisher", c.Publisher}, {"Released", c.ReleaseDate},
		{"Cover date", c.CoverDate}, {"Format", c.Format}, {"Barcode", c.Barcode}} {
		if f.Value != "" {
			facts = append(facts, f)
		}
	}
	if c.Rating > 0 {
		facts = append(facts, itemFact{"Your rating", strconv.FormatFloat(c.Rating, 'f', -1, 64)})
	}
	s.render(w, "item", M{"Title": name, "Nav": "comics", "Name": name, "Info": s.eng.ComicInfo(ctx, *c), "Facts": facts, "Times": reads,
		"TimesTitle": "Each time it was read", "BackURL": "/comics", "BackText": "Back to Comics",
		"NeedsKey": s.cfg.ComicVineKey == "", "KeyHelp": "Add a free Comic Vine key in Settings, under Books and audiobooks, to see covers and descriptions here."})
}

// shelfItemPage shows one book, audiobook or game.
func (s *Server) shelfItemPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	it, events, err := s.st.ShelfItemByID(ctx, id)
	if err != nil || it == nil {
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "item", M{"Title": "Not found", "Nav": "books", "Missing": true, "BackURL": "/books", "BackText": "Back to Books"})
		return
	}
	need := "books"
	if it.MediaType == "game" {
		need = "games"
	}
	if !permsOf(r).can(need) {
		s.forbidden(w, r, need)
		return
	}
	nav, backURL, backText := "books", "/books", "Back to Books"
	if it.MediaType == "game" {
		nav, backURL, backText = "games", "/games", "Back to Games"
	}
	var facts []itemFact
	add := func(label, value string) {
		if value != "" && value != "0" {
			facts = append(facts, itemFact{label, value})
		}
	}
	add("By", it.Creator)
	add("Series", it.Series)
	add("Platform", it.Platform)
	add("Year", strconv.FormatInt(it.Year, 10))
	add("Pages", strconv.FormatInt(it.Pages, 10))
	add("Status", it.Status)
	if it.Rating > 0 {
		add("Your rating", strconv.FormatFloat(it.Rating, 'f', -1, 64))
	}
	add("ISBN", it.ISBN)
	add("From", it.Source)
	type when struct {
		At   int64
		What string
	}
	var times []when
	for i := len(events) - 1; i >= 0 && len(times) < 200; i-- {
		ev := events[i]
		if ev.Kind == "baseline" {
			continue
		}
		what := ev.Kind
		if ev.DurationS > 0 {
			what += fmt.Sprintf(", %d min", max(ev.DurationS/60, 1))
		}
		times = append(times, when{ev.At, what})
	}
	s.render(w, "item", M{"Title": it.Title, "Nav": nav, "Name": it.Title, "Info": s.eng.BookInfo(ctx, *it), "Facts": facts, "Events": times,
		"TimesTitle": "Activity", "BackURL": backURL, "BackText": backText})
}
