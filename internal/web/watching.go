package web

// Pages for watching: rating titles, the watchlist and lists, check-ins,
// the release calendar and its .ics feed, the year in review and search.
// Nothing here writes to Plex.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func (s *Server) routesWatching(root *http.ServeMux, admin *routeMux) {
	admin.HandleFunc("POST /title/{id}/rate", s.rateTitle)
	admin.HandleFunc("POST /checkin", s.checkinStart)
	admin.HandleFunc("POST /checkin/{id}/finish", s.checkinFinish)
	admin.HandleFunc("POST /checkin/{id}/cancel", s.checkinCancel)
	admin.HandleFunc("GET /watchlist", s.watchlistPage)
	admin.HandleFunc("POST /watchlist/add", s.watchlistAdd)
	admin.HandleFunc("POST /watchlist/plex", s.watchlistPlexPush)
	admin.HandleFunc("POST /show/drop", s.showDrop)
	admin.HandleFunc("POST /watchlist/{id}/remove", s.watchlistRemove)
	admin.HandleFunc("GET /lists/{id}", s.watchListPage)
	admin.HandleFunc("POST /lists", s.listCreate)
	admin.HandleFunc("POST /lists/{id}/delete", s.listDelete)
	admin.HandleFunc("POST /lists/{id}/rename", s.listRename)
	admin.HandleFunc("GET /calendar", s.calendarPage)
	admin.HandleFunc("POST /calendar/link", s.calendarLink)
	admin.HandleFunc("POST /calendar/link/off", s.calendarLinkOff)
	admin.HandleFunc("GET /year", s.yearNow)
	admin.HandleFunc("GET /year/{year}", s.yearPage)
	admin.HandleFunc("GET /search", s.searchPage)
	admin.HandleFunc("GET /api/search", s.apiSearch)
	// Public: a calendar app can't sign in, so the feed's own secret link
	// is its key. The app shell files hold nothing private.
	root.HandleFunc("GET /ical/{file}", s.calendarFeed)
	root.HandleFunc("GET /manifest.webmanifest", s.manifest)
	root.HandleFunc("GET /sw.js", s.serviceWorker)
	// The logo at the usual addresses, without signing in: password managers,
	// bookmarks, home screens and dashboards look there, not in the page.
	// Search engines have no business here, and password managers look for the
	// page to change a password at an agreed address. Neither needs signing in.
	root.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "User-agent: *\nDisallow: /\n")
	})
	root.Handle("GET /.well-known/change-password", http.RedirectHandler("/security", http.StatusFound))
	for path, file := range rootIcons {
		root.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/static/" + file
			if strings.HasSuffix(file, ".ico") {
				// The same on every system: Linux and macOS name .ico differently.
				w.Header().Set("Content-Type", "image/x-icon")
			}
			staticFiles().ServeHTTP(w, r2)
		})
	}
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

// backTo is where a form returns: its "back" field, else the page it came from.
func backTo(r *http.Request, def string) string {
	if b := r.FormValue("back"); b != "" {
		return safeBack(b)
	}
	if ref, err := url.Parse(r.Header.Get("Referer")); err == nil && ref.Path != "" {
		return safeBack(ref.RequestURI())
	}
	return def
}

// whoFor is whose rating, check-in or watched ticks a page means: the person
// picked, else the main person.
func (s *Server) whoFor(ctx context.Context, picked string) string {
	if p := strings.TrimSpace(picked); p != "" && p != "all" {
		return p
	}
	users, _ := s.visibleUsers(ctx)
	return s.defaultUser(users)
}

// ---------- ratings ----------

func (s *Server) rateTitle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	rating, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("rating")), 64)
	if err != nil {
		rating = -1
	}
	user := s.whoFor(ctx, r.FormValue("user"))
	sent, err := s.eng.RateTitle(ctx, id, user, rating)
	if err != nil {
		if wantsJSON(r) {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.flash(w, r, backTo(r, "/title/"+strconv.FormatInt(id, 10)), "Couldn't save the rating: "+err.Error()+".")
		return
	}
	inPlex := ""
	if s.ownPlex(ctx, user) {
		inPlex = s.eng.RateInPlex(ctx, id, user, s.st.Rating(ctx, id, user))
	}
	msg := ratingMessage(rating, sent, inPlex)
	if wantsJSON(r) {
		writeJSON(w, M{"ok": true, "rating": rating, "sent_to": sent, "plex": inPlex, "message": msg})
		return
	}
	s.flash(w, r, backTo(r, "/title/"+strconv.FormatInt(id, 10)), msg)
}

// ownPlex says whether user is the signed-in person's own Plex account. A
// rating goes to Plex only then: rating for someone else stays here.
func (s *Server) ownPlex(ctx context.Context, user string) bool {
	p := permsIn(ctx)
	if p.owner && s.eng.IsPlexOwner(ctx, user) {
		return true
	}
	return p.plexUser != "" && strings.EqualFold(p.plexUser, user)
}

func ratingMessage(rating float64, sent []string, inPlex string) string {
	later := " Plex isn't answering; it gets this as soon as it does."
	if rating == 0 {
		switch inPlex {
		case core.PlexTook:
			return "Rating cleared here and in Plex. Other services keep theirs."
		case core.PlexLater:
			return "Rating cleared here." + later + " Other services keep theirs."
		}
		return "Rating cleared here. Other services keep theirs."
	}
	msg := "Rated " + strconv.FormatFloat(rating, 'f', -1, 64) + " of 10"
	switch inPlex {
	case core.PlexTook:
		msg += ", and it's in Plex now."
	case core.PlexLater:
		msg += "." + later
	case core.PlexMissing:
		msg += ". This title isn't in Plex."
	default:
		msg += "."
	}
	if len(sent) > 0 {
		msg += " Also sending it to " + strings.Join(sent, ", ") + "."
	}
	return msg
}

// ---------- check-ins ----------

func (s *Server) checkinStart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	c, err := s.eng.CheckIn(ctx, id, s.whoFor(ctx, r.FormValue("user")))
	to := backTo(r, "/")
	if err != nil {
		s.flash(w, r, to, "Couldn't check in: "+err.Error()+".")
		return
	}
	s.flash(w, r, to, fmt.Sprintf("Checked in to %s. It's recorded as watched at %s, unless you finish or cancel it sooner.",
		c.Media.Display(), time.Unix(c.EndsAt, 0).Local().Format("3:04 pm")))
}

func (s *Server) checkinFinish(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	ok, err := s.eng.FinishCheckIn(r.Context(), id, time.Time{})
	to := backTo(r, "/")
	switch {
	case err != nil:
		s.flash(w, r, to, "Couldn't finish the check-in: "+err.Error()+".")
	case !ok:
		s.flash(w, r, to, "That check-in had already ended.")
	default:
		s.flash(w, r, to, "Recorded as watched.")
	}
}

func (s *Server) checkinCancel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.eng.CancelCheckIn(r.Context(), id); err != nil {
		s.flash(w, r, backTo(r, "/"), "Couldn't cancel the check-in: "+err.Error()+".")
		return
	}
	s.flash(w, r, backTo(r, "/"), "Check-in cancelled. Nothing was added to your history.")
}

// ---------- watchlist and lists ----------

// watchFilter narrows a list: all, unwatched, watched, movie or show.
const watchPageSize = 100

func watchFilter(items []store.WatchItem, f string) []store.WatchItem {
	if f == "" || f == "all" {
		return items
	}
	var out []store.WatchItem
	for _, it := range items {
		switch {
		case f == "unwatched" && it.Plays == 0, f == "watched" && it.Plays > 0, f == it.Kind:
			out = append(out, it)
		}
	}
	return out
}

func (s *Server) watchlistPage(w http.ResponseWriter, r *http.Request) {
	s.renderWatchList(w, r, 0)
}

func (s *Server) watchListPage(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id <= 0 {
		http.Redirect(w, r, "/watchlist", http.StatusSeeOther)
		return
	}
	s.renderWatchList(w, r, id)
}

func (s *Server) renderWatchList(w http.ResponseWriter, r *http.Request, listID int64) {
	ctx := r.Context()
	users, _ := s.visibleUsers(ctx)
	user := s.whoFor(ctx, r.URL.Query().Get("user"))
	lists, err := s.st.WatchLists(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	title, cur := "Watchlist", store.WatchList{}
	if listID > 0 {
		l, ok := s.st.WatchListByID(ctx, listID)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			s.render(w, "watchlist", M{"Title": "Not found", "Nav": "watchlist", "Missing": true, "Lists": lists})
			return
		}
		title, cur = l.Name, l
	}
	all, err := s.st.WatchItems(ctx, listID, user)
	if err != nil {
		s.fail(w, err)
		return
	}
	all = s.libFilterOf(r).watchItems(all)
	f := r.URL.Query().Get("show")
	items := watchFilter(all, f)
	// Imported watchlists can hold thousands of titles: show them a page at a time.
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pages := max(1, (len(items)+watchPageSize-1)/watchPageSize)
	page = min(max(page, 1), pages)
	shown := items[(page-1)*watchPageSize : min(page*watchPageSize, len(items))]
	counts := M{"all": len(all), "unwatched": len(watchFilter(all, "unwatched")), "watched": len(watchFilter(all, "watched")),
		"movie": len(watchFilter(all, "movie")), "show": len(watchFilter(all, "show"))}
	self := "/watchlist"
	if listID > 0 {
		self = "/lists/" + strconv.FormatInt(listID, 10)
	}
	pager := M{"Page": page, "Pages": pages, "Prev": page - 1, "Next": page + 1, "Total": len(items)}
	var dropped []store.DroppedShow
	if listID == 0 && user != "" {
		dropped, _ = s.st.DroppedShows(ctx, user)
	}
	var posters map[int64]string
	if _, app := w.(pageJSONWriter); app { // the website draws its own through the poster template func
		posters = map[int64]string{}
		for _, it := range shown {
			if u := s.posterURL(it.Kind, it.Title+yearSuffix(it.Year)); u != "" {
				posters[it.ID] = u
			}
		}
	}
	s.render(w, "watchlist", M{"Title": title, "Nav": "watchlist", "ListID": listID, "List": cur, "Lists": lists, "Items": shown,
		"Posters": posters, "Counts": counts, "Filter": f, "Self": self, "User": user, "Users": users, "Flash": takeFlash(w, r), "Pager": pager, "Dropped": dropped,
		"PlexPush": s.plexPushView(ctx, listID)})
}

func (s *Server) watchlistAdd(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	num := func(k string) int { n, _ := strconv.Atoi(strings.TrimSpace(r.FormValue(k))); return n }
	it := store.WatchItem{Kind: r.FormValue("kind"), Title: r.FormValue("title"), Year: num("year"), IMDB: strings.TrimSpace(r.FormValue("imdb")),
		TMDB: num("tmdb"), TVDB: num("tvdb")}
	if it.Kind == model.Episode {
		it.Kind = "show"
	}
	it.ListID, _ = strconv.ParseInt(r.FormValue("list"), 10, 64)
	where := "your watchlist"
	if name := strings.TrimSpace(r.FormValue("newlist")); name != "" {
		id, err := s.st.CreateWatchList(ctx, name, "web")
		if err != nil {
			s.flash(w, r, backTo(r, "/watchlist"), "Couldn't make the list: "+err.Error()+".")
			return
		}
		it.ListID = id
	}
	if it.ListID > 0 {
		l, ok := s.st.WatchListByID(ctx, it.ListID)
		if !ok {
			s.flash(w, r, backTo(r, "/watchlist"), "That list no longer exists.")
			return
		}
		where = "“" + l.Name + "”"
	}
	_, added, err := s.st.AddWatchItem(ctx, it)
	to := backTo(r, "/watchlist")
	switch {
	case errors.Is(err, store.ErrBadWatchItem):
		s.flash(w, r, to, "Type a title, and pick movie or show.")
	case err != nil:
		s.fail(w, err)
	case !added:
		s.flash(w, r, to, strings.TrimSpace(it.Title)+" is already on "+where+".")
	default:
		s.flash(w, r, to, "Added "+strings.TrimSpace(it.Title)+" to "+where+".")
	}
}

func (s *Server) watchlistRemove(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	ok, err := s.st.RemoveWatchItem(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	msg := "Removed."
	if !ok {
		msg = "That was already removed."
	}
	if t := strings.TrimSpace(r.FormValue("title")); t != "" && ok {
		msg = "Removed " + t + "."
	}
	s.flash(w, r, backTo(r, "/watchlist"), msg)
}

func (s *Server) listCreate(w http.ResponseWriter, r *http.Request) {
	id, err := s.st.CreateWatchList(r.Context(), r.FormValue("name"), "web")
	if err != nil {
		s.flash(w, r, "/watchlist", "Couldn't make the list: "+err.Error()+".")
		return
	}
	to := "/lists/" + strconv.FormatInt(id, 10)
	if appWants(r) {
		l, _ := s.st.WatchListByID(r.Context(), id)
		answerJSON(w, M{"ok": true, "message": "Made the list “" + l.Name + "”.", "id": id, "url": to})
		return
	}
	back(w, r, to)
}

func (s *Server) listRename(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	to := "/lists/" + strconv.FormatInt(id, 10)
	l, ok := s.st.WatchListByID(r.Context(), id)
	if !ok {
		s.flash(w, r, "/watchlist", "That list no longer exists.")
		return
	}
	name, err := s.st.RenameWatchList(r.Context(), id, r.FormValue("name"))
	if err != nil {
		s.flash(w, r, to, "Couldn't rename the list: "+err.Error()+".")
		return
	}
	s.flash(w, r, to, "Renamed “"+l.Name+"” to “"+name+"”.")
}

func (s *Server) listDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	l, ok := s.st.WatchListByID(r.Context(), id)
	if !ok {
		s.flash(w, r, "/watchlist", "That list no longer exists.")
		return
	}
	if err := s.st.DeleteWatchList(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/watchlist", "Deleted the list “"+l.Name+"”. Your watchlist wasn't changed.")
}

// watchingFor is a title's place on the watchlist, for its page.
func (s *Server) watchingFor(ctx context.Context, kind, title string, year int) int64 {
	if kind == model.Episode {
		kind, year = "show", 0
	}
	return s.st.WatchItemID(ctx, 0, kind, title, year)
}

// titleWatching adds rating, watchlist and check-in details to a title page.
func (s *Server) titleWatching(ctx context.Context, data M, m model.Media, user string) {
	who := s.whoFor(ctx, user)
	data["RateFor"] = who
	data["MyRating"] = s.st.Rating(ctx, m.ID, who)
	data["RateTo"] = s.eng.RatingTargets(ctx, m.Kind)
	data["Stars"] = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if m.Kind == model.Episode {
		data["WatchKind"], data["WatchTitle"], data["WatchYear"] = "show", m.ShowTitle, 0
		data["WatchID"] = s.watchingFor(ctx, "show", m.ShowTitle, 0)
	} else {
		data["WatchKind"], data["WatchTitle"], data["WatchYear"] = "movie", m.Title, m.Year
		data["WatchID"] = s.watchingFor(ctx, "movie", m.Title, m.Year)
	}
	if open, _ := s.st.OpenCheckins(ctx, ""); len(open) > 0 {
		for _, c := range open {
			if c.MediaID == m.ID {
				c := c
				data["Checkin"] = &c
			}
		}
	}
	data["Lists"], _ = s.st.WatchLists(ctx)
}

// ---------- calendar ----------

type calDay struct {
	Date    time.Time
	InMonth bool
	Today   bool
	Items   []calItem
}

type calItem struct {
	core.ComingSoon
	Mine bool // a show this person watches, or a title on the watchlist
	URL  string
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

func (s *Server) calendarPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	view := q.Get("view")
	if view != "week" {
		view = "month"
	}
	today := dayStart(time.Now())
	anchor := today
	if t, err := time.ParseInLocation("2006-01-02", q.Get("d"), time.Local); err == nil {
		anchor = t
	}
	var from, to, prev, next time.Time
	if view == "week" {
		from = anchor.AddDate(0, 0, -int(anchor.Weekday()))
		to = from.AddDate(0, 0, 7)
		prev, next = from.AddDate(0, 0, -7), to
	} else {
		first := time.Date(anchor.Year(), anchor.Month(), 1, 0, 0, 0, 0, time.Local)
		from = first.AddDate(0, 0, -int(first.Weekday()))
		last := first.AddDate(0, 1, 0)
		to = last.AddDate(0, 0, (7-int(last.Weekday()))%7)
		prev, next = first.AddDate(0, -1, 0), last
		anchor = first
	}
	cal := s.eng.Calendar(ctx, from, to)
	cal.Items = s.libFilterOf(r).soon(cal.Items)
	user := s.whoFor(ctx, q.Get("user"))
	mineOnly := q.Get("mine") == "1"
	mine := s.mineSet(ctx, user)
	days := map[string]*calDay{}
	var order []*calDay
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		cd := &calDay{Date: d, InMonth: view == "week" || d.Month() == anchor.Month(), Today: d.Equal(today)}
		days[d.Format("2006-01-02")] = cd
		order = append(order, cd)
	}
	shown := 0
	for _, it := range cal.Items {
		ci := calItem{ComingSoon: it, Mine: mine[strings.ToLower(it.Title)]}
		if mineOnly && !ci.Mine {
			continue
		}
		if it.Kind == "episode" {
			ci.URL = showURL(it.Title, -1)
		} else {
			ci.URL = findURL("movie", it.Title)
		}
		if d := days[time.Unix(it.At, 0).Local().Format("2006-01-02")]; d != nil {
			d.Items = append(d.Items, ci)
			shown++
		}
	}
	link := func(d time.Time, v string) string {
		u := url.Values{"d": {d.Format("2006-01-02")}}
		if v == "week" {
			u.Set("view", "week")
		}
		if mineOnly {
			u.Set("mine", "1")
		}
		return "/calendar?" + u.Encode()
	}
	label := anchor.Format("January 2006")
	if view == "week" {
		label = "Week of " + from.Format("Jan 2, 2006")
	}
	feed, _ := s.st.GetKV(ctx, calendarFeedKey)
	s.render(w, "calendar", M{"Title": "Calendar", "Nav": "calendar", "View": view, "Label": label, "Days": order, "Shown": shown,
		"Problem": cal.Problem, "NoArr": cal.NoArr, "MineOnly": mineOnly, "Prev": link(prev, view), "Next": link(next, view),
		"Today": link(today, view), "Month": link(anchor, "month"), "Week": link(anchor, "week"), "HasFeed": feed != "",
		"Flash":    takeFlash(w, r),
		"WeekDays": []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}, "ToggleMine": func() string {
			u := url.Values{"d": {anchor.Format("2006-01-02")}}
			if view == "week" {
				u.Set("view", "week")
			}
			if !mineOnly {
				u.Set("mine", "1")
			}
			return "/calendar?" + u.Encode()
		}()})
}

// mineSet is shows someone has watched and titles on the watchlist, in
// lower case, so the calendar can pick out what they follow.
func (s *Server) mineSet(ctx context.Context, user string) map[string]bool {
	all, err := s.st.FollowedTitles(ctx, user)
	if err != nil {
		return map[string]bool{}
	}
	dropped := s.st.DroppedSet(ctx, user)
	if len(dropped) == 0 {
		return all
	}
	out := make(map[string]bool, len(all)) // the cached map is shared: copy it
	for t := range all {
		if !dropped[t] {
			out[t] = true
		}
	}
	return out
}

// showDrop drops a show for one person, or undrops it.
func (s *Server) showDrop(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	title, user := strings.TrimSpace(r.FormValue("title")), strings.TrimSpace(r.FormValue("user"))
	back := showURL(title, -1)
	if b := r.FormValue("back"); b != "" {
		back = safeBack(b)
	}
	if title == "" || user == "" {
		s.flash(w, r, back, "Pick a person first, then try again.")
		return
	}
	if r.FormValue("undo") == "1" {
		if err := s.st.UndropShow(ctx, user, title); err != nil {
			s.fail(w, err)
			return
		}
		s.flash(w, r, back, title+" is back. "+personName(user)+" will be reminded about new episodes again.")
		return
	}
	if err := s.st.DropShow(ctx, user, title); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, back, "Dropped "+title+" for "+personName(user)+". No more reminders about it; anything watched is still recorded. Undrop it here any time.")
}

const calendarFeedKey = "calendar_feed_hash"

// calendarLink makes a new private calendar link and shows it once. Only
// its hash is kept, so an old link stops working.
func (s *Server) calendarLink(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		s.fail(w, err)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	if err := s.st.SetKV(r.Context(), calendarFeedKey, store.HashSecret(token)); err != nil {
		s.fail(w, err)
		return
	}
	feed := s.baseURL(r) + "/ical/" + token + ".ics"
	if appWants(r) { // the app shows the new link once, as the page does
		answerJSON(w, M{"ok": true, "message": "Here's your new calendar link. Add it to your calendar app; any older link stops working.", "url": feed})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "calendar", M{"Title": "Calendar link", "Nav": "calendar", "NewFeed": feed})
}

func (s *Server) calendarLinkOff(w http.ResponseWriter, r *http.Request) {
	if err := s.st.SetKV(r.Context(), calendarFeedKey, ""); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/calendar", "The calendar link is off. Calendars using it stop updating.")
}

// calendarFeed serves the release calendar as iCalendar, for a phone or
// computer calendar to subscribe to. The link's secret is its only key.
func (s *Server) calendarFeed(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutSuffix(r.PathValue("file"), ".ics")
	want, _ := s.st.GetKV(r.Context(), calendarFeedKey)
	if !ok || token == "" || want == "" || !sameHash(store.HashSecret(token), want) {
		http.NotFound(w, r)
		return
	}
	today := dayStart(time.Now())
	cal := s.eng.Calendar(r.Context(), today.AddDate(0, 0, -7), today.AddDate(0, 0, 90))
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Write([]byte(icsCalendar(cal.Items, time.Now())))
}

func sameHash(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// icsCalendar writes releases as an RFC 5545 calendar: episodes at their air
// time, movie releases as all-day events.
func icsCalendar(items []core.ComingSoon, now time.Time) string {
	var b strings.Builder
	line := func(s string) {
		// Fold at 75 octets, without splitting a UTF-8 character.
		for len(s) > 75 {
			cut := 75
			for cut > 0 && s[cut]&0xC0 == 0x80 {
				cut--
			}
			b.WriteString(s[:cut] + "\r\n")
			s = " " + s[cut:]
		}
		b.WriteString(s + "\r\n")
	}
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//BackTrackarr//Calendar//EN")
	line("CALSCALE:GREGORIAN")
	line("METHOD:PUBLISH")
	line("X-WR-CALNAME:BackTrackarr releases")
	line("REFRESH-INTERVAL;VALUE=DURATION:PT6H")
	stamp := now.UTC().Format("20060102T150405Z")
	for _, it := range items {
		summary := it.Title
		if it.Kind == "episode" {
			summary += " " + episodeCodeOf(it)
		} else {
			summary += " (" + it.What + ")"
		}
		uid := store.HashSecret(it.Kind + "|" + it.Title + "|" + it.Detail + "|" + it.What + "|" + it.From)[:32]
		line("BEGIN:VEVENT")
		line("UID:" + uid + "@backtrackarr")
		line("DTSTAMP:" + stamp)
		t := time.Unix(it.At, 0)
		if it.DateOnly {
			day := t.UTC()
			line("DTSTART;VALUE=DATE:" + day.Format("20060102"))
			line("DTEND;VALUE=DATE:" + day.AddDate(0, 0, 1).Format("20060102"))
		} else {
			line("DTSTART:" + t.UTC().Format("20060102T150405Z"))
			line("DURATION:PT30M")
		}
		line("SUMMARY:" + icsText(summary))
		desc := it.Detail
		if it.From != "" {
			desc = strings.TrimSpace(desc + "\nFrom " + it.From)
		}
		if desc != "" {
			line("DESCRIPTION:" + icsText(desc))
		}
		line("TRANSP:TRANSPARENT")
		line("END:VEVENT")
	}
	line("END:VCALENDAR")
	return b.String()
}

func episodeCodeOf(it core.ComingSoon) string {
	return fmt.Sprintf("S%02dE%02d", it.Season, it.Episode)
}

func icsText(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", "").Replace(s)
}

// ---------- year in review ----------

type yearTop struct {
	Title   string
	Year    int
	Count   int
	MediaID int64
}

type monthRow struct {
	Name             string
	Movies, Episodes int
	Plays            int
}

// YearReview is one year of watching.
type YearReview struct {
	Year                                 int
	Years                                []int
	Plays, Movies, Episodes, Shows, Days int
	Seconds                              int64
	Untimed                              int // plays with no running time known
	Months                               []monthRow
	MaxMonth                             int
	TopMovies, TopShows                  []yearTop
	BingeShow, BingeDay                  string
	BingeN                               int
	BusyDay                              string
	BusyN                                int
	Weekday                              string
	Streak                               int
	First, Last                          store.YearPlay
	Decades                              []store.NameCount
	DecadeMax                            int64
	Heat                                 *Activity
}

func (s *Server) yearNow(w http.ResponseWriter, r *http.Request) {
	to := "/year/" + strconv.Itoa(time.Now().Year())
	if u := r.URL.Query().Get("user"); u != "" {
		to += "?user=" + url.QueryEscape(u)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *Server) yearPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	year, err := strconv.Atoi(r.PathValue("year"))
	if err != nil || year < 1900 || year > 3000 {
		http.Redirect(w, r, "/year", http.StatusSeeOther)
		return
	}
	user := r.URL.Query().Get("user")
	users, _ := s.visibleUsers(ctx)
	from := time.Date(year, 1, 1, 0, 0, 0, 0, time.Local)
	plays, err := s.st.PlaysBetween(ctx, from, from.AddDate(1, 0, 0), user, permsOf(r).hiddenLibList()...)
	if err != nil {
		s.fail(w, err)
		return
	}
	y := buildYear(year, plays, time.Now())
	lo, hi := s.st.PlayYearRange(ctx)
	if lo == 0 {
		lo, hi = year, year
	}
	hi = max(hi, time.Now().Year())
	for v := hi; v >= lo; v-- {
		y.Years = append(y.Years, v)
	}
	s.render(w, "year", M{"Title": fmt.Sprintf("%d in review", year), "Nav": "year", "Y": y, "User": user, "Users": users})
}

// buildYear works out the year in review from its plays.
func buildYear(year int, plays []store.YearPlay, now time.Time) *YearReview {
	y := &YearReview{Year: year, Months: make([]monthRow, 12)}
	for i := range y.Months {
		y.Months[i].Name = time.Month(i + 1).String()[:3]
	}
	movies, shows := map[int64]*yearTop{}, map[string]*yearTop{}
	perDay := map[string]int{}
	binge := map[string]int{} // day|show → episodes
	decades := map[int]int{}
	weekdays := make([]int, 7)
	for _, p := range plays {
		t := time.Unix(p.At, 0).In(time.Local)
		day := t.Format("2006-01-02")
		perDay[day]++
		weekdays[t.Weekday()]++
		m := &y.Months[t.Month()-1]
		m.Plays++
		y.Plays++
		if p.DurationS > 0 {
			y.Seconds += int64(p.DurationS)
		} else {
			y.Untimed++
		}
		if p.Kind == model.Movie {
			y.Movies++
			m.Movies++
			mv := movies[p.MediaID]
			if mv == nil {
				mv = &yearTop{Title: p.Title, Year: p.Year, MediaID: p.MediaID}
				movies[p.MediaID] = mv
				if p.Year > 0 {
					decades[p.Year/10*10]++
				}
			}
			mv.Count++
		} else {
			y.Episodes++
			m.Episodes++
			sh := shows[p.Show]
			if sh == nil {
				sh = &yearTop{Title: p.Show}
				shows[p.Show] = sh
			}
			sh.Count++
			binge[day+"|"+p.Show]++
		}
	}
	for _, m := range y.Months {
		y.MaxMonth = max(y.MaxMonth, m.Plays)
	}
	top := func(m map[string]*yearTop) []yearTop {
		var out []yearTop
		for _, v := range m {
			out = append(out, *v)
		}
		sort.Slice(out, func(a, b int) bool {
			if out[a].Count != out[b].Count {
				return out[a].Count > out[b].Count
			}
			return out[a].Title < out[b].Title
		})
		if len(out) > 10 {
			out = out[:10]
		}
		return out
	}
	mv := map[string]*yearTop{}
	for _, v := range movies {
		mv[fmt.Sprintf("%s\x00%d\x00%d", v.Title, v.Year, v.MediaID)] = v
	}
	y.TopMovies, y.TopShows, y.Shows, y.Days = top(mv), top(shows), len(shows), len(perDay)
	for k, n := range binge {
		day, show, _ := strings.Cut(k, "|")
		if n > y.BingeN || n == y.BingeN && day < y.BingeDay {
			y.BingeN, y.BingeDay, y.BingeShow = n, day, show
		}
	}
	if y.BingeN < 3 {
		y.BingeN, y.BingeDay, y.BingeShow = 0, "", "" // two episodes in an evening isn't a binge
	}
	for d, n := range perDay {
		if n > y.BusyN || n == y.BusyN && d < y.BusyDay {
			y.BusyN, y.BusyDay = n, d
		}
	}
	best := 0
	for i, n := range weekdays {
		if n > weekdays[best] {
			best = i
		}
	}
	if y.Plays > 0 {
		y.Weekday = time.Weekday(best).String()
		y.First, y.Last = plays[0], plays[len(plays)-1]
	}
	// The longest run of days in a row with a play.
	run := 0
	for d := time.Date(year, 1, 1, 0, 0, 0, 0, time.Local); d.Year() == year; d = d.AddDate(0, 0, 1) {
		if perDay[d.Format("2006-01-02")] > 0 {
			run++
			y.Streak = max(y.Streak, run)
		} else {
			run = 0
		}
	}
	var ds []int
	for d := range decades {
		ds = append(ds, d)
	}
	sort.Ints(ds)
	for _, d := range ds {
		y.Decades = append(y.Decades, store.NameCount{Name: strconv.Itoa(d) + "s", Count: int64(decades[d])})
		y.DecadeMax = max(y.DecadeMax, int64(decades[d]))
	}
	y.Heat = yearHeat(year, perDay, now)
	return y
}

// yearHeat lays out one calendar year as a heatmap, a column per week.
func yearHeat(year int, counts map[string]int, now time.Time) *Activity {
	a := &Activity{}
	first := time.Date(year, 1, 1, 0, 0, 0, 0, time.Local)
	start := first.AddDate(0, 0, -int(first.Weekday()))
	end := time.Date(year, 12, 31, 0, 0, 0, 0, time.Local)
	today := dayStart(now)
	maxN := 0
	for _, n := range counts {
		maxN = max(maxN, n)
	}
	a.BestDay = maxN
	lastMonth, col := -1, 0
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		col = int(d.Sub(start).Hours()+12) / 24 / 7
		if d.Before(first) {
			continue
		}
		n := counts[d.Format("2006-01-02")]
		day := activityDay{Date: d.Format("Mon 2 Jan 2006"), N: n, X: heatLeft + col*heatCell, Y: heatTop + int(d.Weekday())*heatCell, Future: d.After(today)}
		if n > 0 {
			day.Level = min(4, 1+(n-1)*4/max(maxN, 1))
			a.Total += n
			a.ActiveDays++
		}
		a.Days = append(a.Days, day)
		if int(d.Month()) != lastMonth && d.Day() <= 7 && (d.Weekday() == time.Sunday || d.Day() == 1) {
			a.Months = append(a.Months, monthLabel{d.Format("Jan"), heatLeft + col*heatCell})
			lastMonth = int(d.Month())
		}
	}
	a.Width = heatLeft + (col+1)*heatCell
	return a
}

// ---------- search ----------

type searchResult struct {
	store.SearchHit
	URL   string `json:"url"`
	Label string `json:"label"` // what it is, in words
	// Unseen is a film, show or episode that is in Plex and nobody watched.
	Unseen bool `json:"unseen,omitempty"`
}

// search finds titles, at most limit of each kind, leaving out what is hidden
// from the person: sections, and Plex libraries.
func (s *Server) search(ctx context.Context, q string, limit int, hide map[string]bool) ([]searchResult, error) {
	p := permsIn(ctx)
	libs := p.hiddenLibList()
	ask := limit
	if len(libs) > 0 {
		ask = limit * 2 // room for the ones left out
	}
	hits, err := s.st.Search(ctx, q, ask, libs...)
	if err != nil {
		return nil, err
	}
	out := make([]searchResult, 0, len(hits))
	each := map[string]int{}
	for _, h := range hits {
		if shelfKindHidden(hide, h.Kind) || each[h.Kind] == limit {
			continue
		}
		if h.ID > 0 && (h.Kind == model.Movie || h.Kind == model.Episode) && s.mediaHidden(ctx, p, h.ID) {
			continue // in a Plex library hidden from them
		}
		if h.Kind == "show" && s.libFilterFor(ctx, p).show(h.Title) {
			continue
		}
		if h.Kind == "album" && hide["books"] && s.bookLibrary(ctx, h.Library) {
			continue
		}
		r := searchResult{SearchHit: h}
		switch h.Kind {
		case model.Movie:
			r.URL, r.Label = "/title/"+strconv.FormatInt(h.ID, 10), "Movie"
			if h.InPlex {
				r.URL = kindURL("movie", h.Title, h.Year)
			}
		case model.Episode:
			r.URL, r.Label = "/title/"+strconv.FormatInt(h.ID, 10), fmt.Sprintf("Episode · %s S%02dE%02d", h.Show, h.Season, h.Episode)
			if h.InPlex {
				r.URL = showURL(h.Show, h.Season)
			}
		case "show":
			r.URL, r.Label = showURL(h.Title, -1), "Show"
		case "album":
			r.URL, r.Label = "/library?"+url.Values{"q": {h.Title}, "type": {"album"}}.Encode(), "Album"
		default:
			r.URL, r.Label = "/item/"+strconv.FormatInt(h.ID, 10), strings.ToUpper(h.Kind[:1])+h.Kind[1:]
		}
		if h.InPlex && h.Kind != "album" {
			r.Unseen = true
			r.Label += " · not watched yet"
		}
		each[h.Kind]++
		out = append(out, r)
	}
	return out, nil
}

// bookLibrary says whether a Plex library is one for books: audiobooks are
// kept in a music library, so only its name tells.
func (s *Server) bookLibrary(ctx context.Context, section string) bool {
	libs, err := s.st.PlexLibraries(ctx)
	if err != nil {
		return true // better one title too few than one that is hidden
	}
	for _, l := range libs {
		if l.ID == section {
			return strings.Contains(strings.ToLower(l.Title), "book")
		}
	}
	return false
}

// quickResults picks n for the search box: the exact name first, then a turn
// for each kind, so a long row of films doesn't push out a show.
func quickResults(all []searchResult, q string, n int) []searchResult {
	q = strings.TrimSpace(q)
	pick := map[int]bool{}
	for i, r := range all {
		if strings.EqualFold(r.Title, q) && len(pick) < n {
			pick[i] = true
		}
	}
	for turn := 0; len(pick) < min(n, len(all)); turn++ {
		seen := map[string]int{}
		for i, r := range all {
			if seen[r.Kind]++; seen[r.Kind] == turn+1 && len(pick) < n {
				pick[i] = true
			}
		}
	}
	out := make([]searchResult, 0, len(pick))
	for _, exact := range []bool{true, false} {
		for i, r := range all {
			if pick[i] && strings.EqualFold(r.Title, q) == exact {
				out = append(out, r)
			}
		}
	}
	return out
}

func (s *Server) searchPage(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	hide := s.hidden(r)
	res, err := s.search(r.Context(), q, 30, hide)
	if err != nil {
		s.fail(w, err)
		return
	}
	groups := []struct {
		Name  string
		Items []searchResult
	}{{"Movies", nil}, {"Shows", nil}, {"Episodes", nil}, {"Books and games", nil}, {"Albums", nil}}
	if hide["books"] {
		groups[3].Name = "Games"
	} else if hide["games"] {
		groups[3].Name = "Books"
	}
	for _, h := range res {
		i := 3
		switch h.Kind {
		case model.Movie:
			i = 0
		case "show":
			i = 1
		case model.Episode:
			i = 2
		case "album":
			i = 4
		}
		groups[i].Items = append(groups[i].Items, h)
	}
	s.render(w, "search", M{"Title": "Search", "Nav": "search", "Q": q, "Groups": groups, "Count": len(res)})
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	var mu sync.Mutex
	t := newSteps() // the lookups run side by side, so each is timed on its own
	ctx := store.WithSearchTimes(r.Context(), func(kind string, took time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		t.parts = append(t.parts, fmt.Sprintf("%s;dur=%d", kind, took.Milliseconds()))
	})
	res, err := s.search(ctx, q, 8, s.hidden(r))
	t.header(w)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"items": quickResults(res, q, 8)})
}

// ---------- app shell (PWA) ----------

func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	hide := s.hiddenFor(r.Context(), s.themeUser(r)) // it sits outside the sign-in guard
	shortcuts := []M{}
	for _, sc := range []struct{ key, name, url string }{{"watchlist", "Watchlist", "/watchlist"}, {"calendar", "Calendar", "/calendar"}, {"", "History", "/history"}} {
		if !hide[sc.key] {
			shortcuts = append(shortcuts, M{"name": sc.name, "url": sc.url})
		}
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	writeJSONTo(w, M{
		"name": "BackTrackarr", "short_name": "BackTrackarr", "id": "/", "start_url": "/", "scope": "/",
		"display": "standalone", "background_color": "#f6f6f4", "theme_color": "#c2410c",
		"description": "Your watch history, watchlist and what's coming up.",
		"icons": []M{
			{"src": "/static/icon-192.png", "sizes": "192x192", "type": "image/png", "purpose": "any"},
			{"src": "/static/logo-512.png", "sizes": "512x512", "type": "image/png", "purpose": "any"},
			{"src": "/static/favicon.svg", "sizes": "any", "type": "image/svg+xml"},
		},
		"shortcuts": shortcuts,
	})
}

// serviceWorker is served from the root so it may look after every page.
// It only ever stores the public files under /static/; pages and API
// answers always come from the server.
func (s *Server) serviceWorker(w http.ResponseWriter, r *http.Request) {
	b, err := assets.ReadFile("static/sw.js")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Service-Worker-Allowed", "/")
	w.Write(b)
}

func writeJSONTo(w http.ResponseWriter, v any) {
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	json.NewEncoder(w).Encode(v)
}

func init() {
	funcs["yearsuffix"] = yearSuffix
	funcs["clock"] = func(unix int64) string { return time.Unix(unix, 0).Local().Format("3:04 pm") }
	funcs["playname"] = func(p store.YearPlay) string {
		if p.Kind == model.Episode {
			return p.Show + " · " + p.Title
		}
		if p.Year > 0 {
			return fmt.Sprintf("%s (%d)", p.Title, p.Year)
		}
		return p.Title
	}
	funcs["onwatchlist"] = func(string, string, int) bool { return false } // replaced per server in New
	funcs["upto"] = func(n int, r float64) bool { return float64(n) <= r+0.25 }
}

// yearSuffix is " (1999)" for a known year, as poster lookups expect.
func yearSuffix(y int) string {
	if y > 0 {
		return fmt.Sprintf(" (%d)", y)
	}
	return ""
}
