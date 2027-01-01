package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The JSON the Android and Mac apps read. They sign in on the login page
// inside the app (so passkeys and two-step sign-in work) and use that
// session; scripts can use an API token. Everything here reads, except
// POST /api/mark, which does what the Mark as watched button does.

func (s *Server) routesAppAPI(admin *routeMux) {
	admin.HandleFunc("GET /api/me", s.apiMe)
	admin.HandleFunc("GET /api/sections", s.apiSections)
	admin.HandleFunc("GET /api/recs", s.apiRecs)
	admin.HandleFunc("GET /api/title/{id}", s.apiTitle)
	admin.HandleFunc("GET /api/show", s.apiShow)
	admin.HandleFunc("GET /api/mark/plan", s.apiMarkPlan)
	admin.HandleFunc("POST /api/mark", s.apiMark)
	admin.HandleFunc("GET /api/unmark/plan", s.apiUnmarkPlan)
	admin.HandleFunc("POST /api/unmark", s.apiUnmark)
	admin.HandleFunc("POST /api/show/drop", s.apiDropShow)
	admin.HandleFunc("POST /api/autodelete", s.apiTitleDelete)
	// For you: the website's actions, answering in JSON under /api (see flash).
	admin.HandleFunc("POST /api/recs/{id}/arr", s.recToArr)
	admin.HandleFunc("POST /api/recs/{id}/ignore", s.recIgnore)
	admin.HandleFunc("POST /api/recs/{id}/watched", s.recWatched)
	admin.HandleFunc("POST /api/recs/{id}/seerr", s.recToSeerr)
	admin.HandleFunc("POST /api/watchlist/add", s.watchlistAdd)
}

// apiUnmarkPlan says which plays Mark as unwatched would remove.
func (s *Server) apiUnmarkPlan(w http.ResponseWriter, r *http.Request) {
	plan, err := s.eng.PlanUnmark(r.Context(), markRequest(r.URL.Query().Get))
	if err != nil {
		jsonError(w, http.StatusBadRequest, "Nothing would be removed: "+err.Error()+".")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"title": plan.Title, "user": plan.User, "plays": plan.Plays, "items": plan.Items, "first": plan.First, "last": plan.Last})
}

// apiUnmark removes those plays from one person's history (never from Plex).
func (s *Server) apiUnmark(w http.ResponseWriter, r *http.Request) {
	msg, err := s.eng.Unmark(r.Context(), markRequest(r.FormValue))
	if err != nil {
		jsonError(w, http.StatusBadRequest, "Mark as unwatched didn't finish: "+err.Error()+".")
		return
	}
	writeJSON(w, M{"ok": true, "message": msg})
}

// apiDropShow drops a show for one person, so it stops being suggested and
// announced, or with undo=1 brings it back. Plays are still recorded.
func (s *Server) apiDropShow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		jsonError(w, http.StatusBadRequest, "Which show? Send its title.")
		return
	}
	_, def := s.people(ctx)
	user := strings.TrimSpace(r.FormValue("user"))
	if user == "" {
		user = def
	}
	undo := r.FormValue("undo") == "1"
	var err error
	if undo {
		err = s.st.UndropShow(ctx, user, title)
	} else {
		err = s.st.DropShow(ctx, user, title)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	msg := personName(user) + " dropped " + title + ". It won't be suggested or announced; anything watched is still recorded."
	if undo {
		msg = title + " is back for " + personName(user) + "."
	}
	writeJSON(w, M{"ok": true, "dropped": !undo, "message": msg})
}

type apiPerson struct {
	Name    string `json:"name"`
	Display string `json:"display"`
	Plays   int64  `json:"plays"`
}

type apiLink struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type apiLibrary struct {
	Where string `json:"where"`
	Note  string `json:"note,omitempty"`
	URL   string `json:"url,omitempty"`
}

// apiInfo is TitleInfo with the parts built for each page.
type apiInfo struct {
	core.TitleInfo
	Links   []apiLink    `json:"links"`
	Library []apiLibrary `json:"library"`
	// AutoDelete is there on a show's or movie's page when Sonarr or Radarr has it.
	AutoDelete *core.TitleDelete `json:"autodelete,omitempty"`
}

func toAPIInfo(t core.TitleInfo) apiInfo {
	out := apiInfo{TitleInfo: t, Links: []apiLink{}, Library: []apiLibrary{}, AutoDelete: t.AutoDelete}
	for _, l := range t.Links {
		out.Links = append(out.Links, apiLink{l.Name, l.URL})
	}
	for _, l := range t.Library {
		out.Library = append(out.Library, apiLibrary{l.Where, l.Note, l.URL})
	}
	return out
}

func (s *Server) people(ctx context.Context) ([]apiPerson, string) {
	users, _ := s.visibleUsers(ctx)
	setDisplayNames(s.eng.DisplayNames(ctx))
	out := []apiPerson{}
	for _, u := range users {
		out = append(out, apiPerson{Name: u.Name, Display: personName(u.Name), Plays: u.Count})
	}
	return out, s.defaultUser(users)
}

// apiUser is whose plays to show: ?user=, "all" for everyone, else the main
// person.
func (s *Server) apiUser(r *http.Request, def string) string {
	return s.pickUser(r, def)
}

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	people, def := s.people(r.Context())
	p := permsOf(r)
	if !p.can("history.everyone") { // only their own Plex person
		mine := []apiPerson{}
		for _, x := range people {
			if x.Name == p.plexUser {
				mine = append(mine, x)
			}
		}
		people, def = mine, p.plexUser
	}
	var can []string
	for _, x := range allPerms {
		if p.can(x.Key) {
			can = append(can, x.Key)
		}
	}
	// Do notices reach this person? Then Frontarr leaves it to them.
	set := s.eng.NotifySettings(r.Context())
	notifies := p.can("notifications") && (set.NotifiesHere() || p.admin && set.Notifies())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"notifies": notifies, "people": people, "default": def, "version": model.Version, "hidden": hiddenList(s.hidden(r)), "names": shownNames(),
		"user": p.user, "admin": p.admin, "can": can, "shown": p.shown, "hidden_libraries": p.hiddenLibList(), "unread_notices": s.unreadFor(r.Context(), p)})
}

func (s *Server) apiRecs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	users, _ := s.visibleUsers(ctx)
	user := s.recsUser(r, users)
	list, err := s.eng.RecList(ctx, user)
	if err != nil {
		s.fail(w, err)
		return
	}
	list = s.libFilterOf(r).recs(list)
	q := r.URL.Query()
	// The same choices as the For you page; the apps' words work too.
	where := map[string]string{"plex": "plex", "notplex": "notplex", "not-in-plex": "notplex",
		"mine": "mine", "streaming": "mine"}[q.Get("where")]
	by := map[string]string{"rating": "rating", "year": "year", "title": "title"}[q.Get("sort")] // newest: as stored
	type apiRec struct {
		store.Rec
		OnWatchlist bool `json:"on_watchlist"`
	}
	out := []apiRec{}
	for _, rec := range s.recsShown(list, pick(q.Get("kind"), "movie", "show"), where, by) {
		if rec.Seen {
			continue
		}
		out = append(out, apiRec{rec, s.watchingFor(ctx, rec.Kind, rec.Title, rec.Year) != 0})
	}
	w.Header().Set("Cache-Control", "no-store")
	// What each card can offer: Add to which Radarr/Sonarr (default first),
	// and Request when Seerr is set up.
	writeJSON(w, M{"user": user, "items": out, "where": where, "sort": by,
		"add_to": M{"movie": s.eng.ArrFor(ctx, "movie"), "show": s.eng.ArrFor(ctx, "show")},
		"seerr":  s.cfg.SeerrURL != "" && s.cfg.SeerrKey != ""})
}

func (s *Server) apiTitle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if s.mediaHidden(r.Context(), permsOf(r), id) {
		lib, _ := s.st.MediaLibraries(r.Context(), id)
		s.forbidden(w, r, libPrefix+lib[0])
		return
	}
	m, err := s.st.GetMedia(ctx, id)
	if err != nil {
		jsonError(w, http.StatusNotFound, "That title is no longer here.")
		return
	}
	_, def := s.people(ctx)
	user := s.apiUser(r, def)
	plays, _ := s.st.MediaPlays(ctx, id, user)
	if plays == nil {
		plays = []store.PlayRow{}
	}
	for i := range plays {
		plays[i].User = personName(plays[i].User)
	}
	ratings, _ := s.st.MediaRatings(ctx, id)
	var info core.TitleInfo
	switch m.Kind {
	case model.Movie:
		info = s.eng.MovieInfo(ctx, m)
		info.AutoDelete = s.eng.TitleDelete(ctx, info)
	case model.Episode:
		info = s.eng.EpisodeInfo(ctx, m)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"media": m, "user": user, "plays": plays, "ratings": ratings, "info": toAPIInfo(info),
		"can_mark": m.Kind == model.Movie || m.Kind == model.Episode})
}

type apiEpisode struct {
	Season   int    `json:"season"`
	Number   int    `json:"number"`
	Title    string `json:"title,omitempty"`
	Released string `json:"released,omitempty"`
	MediaID  int64  `json:"media_id,omitempty"`
	Plays    int    `json:"plays"`
	Last     int64  `json:"last,omitempty"`
	Aired    bool   `json:"aired"`
}

type apiSeason struct {
	Number  int   `json:"number"`
	Total   int   `json:"total"`
	Watched int   `json:"watched"`
	Plays   int   `json:"plays"`
	Last    int64 `json:"last,omitempty"`
}

// apiShow describes a show and its seasons, or one season's episodes with
// ?s=.
func (s *Server) apiShow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	show := strings.TrimSpace(r.URL.Query().Get("t"))
	if s.libFilterOf(r).show(show) {
		s.forbidTitle(w, r, "show", show)
		return
	}
	_, def := s.people(ctx)
	user := s.apiUser(r, def)
	eps, err := s.eng.ShowEpisodes(ctx, show, user)
	if err != nil {
		s.fail(w, err)
		return
	}
	if show == "" || len(eps) == 0 {
		jsonError(w, http.StatusNotFound, "Nothing is recorded for that show yet.")
		return
	}
	season := -1
	if v := r.URL.Query().Get("s"); v != "" {
		season, _ = strconv.Atoi(v)
	}
	out := M{"show": show, "user": user, "dropped": s.st.IsDropped(ctx, user, show)}
	episodes := []apiEpisode{}
	bySeason := map[int]*apiSeason{}
	var order []int
	watched, plays, total := 0, 0, 0
	var last int64
	for _, ep := range eps {
		if season >= 0 && ep.Season != season {
			continue
		}
		total++
		if season >= 0 {
			episodes = append(episodes, apiEpisode{ep.Season, ep.Number, ep.Title, ep.Released, ep.MediaID, ep.Plays, ep.Last, ep.Aired()})
		}
		row := bySeason[ep.Season]
		if row == nil {
			row = &apiSeason{Number: ep.Season}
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
	if season >= 0 {
		out["season"], out["episodes"] = season, episodes
	} else {
		seasons := []apiSeason{}
		for _, n := range order {
			seasons = append(seasons, *bySeason[n])
		}
		out["seasons"] = seasons
		info := s.eng.ShowInfo(ctx, show, 0)
		info.AutoDelete = s.eng.TitleDelete(ctx, info)
		out["info"] = toAPIInfo(info)
		ratings, _ := s.st.ShowRatings(ctx, show)
		out["ratings"] = ratings
	}
	out["watched"], out["total"], out["plays"], out["last"] = watched, total, plays, last
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// apiMarkPlan says what Mark as watched would do, like the page before the
// button. Nothing changes.
func (s *Server) apiMarkPlan(w http.ResponseWriter, r *http.Request) {
	req := markRequest(r.URL.Query().Get)
	plan, err := s.eng.PlanMark(r.Context(), req)
	if err != nil {
		jsonError(w, http.StatusBadRequest, "Nothing would be marked: "+err.Error()+".")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"plan": plan, "nothing": plan.Here == 0 && plan.Plex == 0})
}

// apiMark marks as watched. A movie or episode is done at once; a season or
// show runs as a job, as on the site.
func (s *Server) apiMark(w http.ResponseWriter, r *http.Request) {
	req := markRequest(r.FormValue)
	alsoPlex := r.FormValue("plex") == "1"
	if req.Kind == "movie" || req.Kind == "episode" || req.Episode > 0 {
		msg, err := s.eng.Mark(r.Context(), req, alsoPlex, func(string) {})
		if err != nil {
			jsonError(w, http.StatusBadRequest, "Mark as watched didn't finish: "+err.Error()+".")
			return
		}
		writeJSON(w, M{"ok": true, "message": msg})
		return
	}
	started := s.eng.Jobs.Start(s.eng.Context(), "mark watched: "+req.Show, func(ctx context.Context, report func(string)) error {
		msg, err := s.eng.Mark(ctx, req, alsoPlex, report)
		if err == nil {
			report(msg)
		}
		return err
	})
	if !started {
		jsonError(w, http.StatusConflict, "That show is already being marked.")
		return
	}
	writeJSON(w, M{"ok": true, "message": "Marking " + req.Show + " as watched. It finishes in the background."})
}

// unreadFor is the bell's number, for those who may see notices.
func (s *Server) unreadFor(ctx context.Context, p permSet) int {
	if p.user == "" || !p.can("notifications") {
		return 0
	}
	return s.unreadNotices(ctx, p)
}
