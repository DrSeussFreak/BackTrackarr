package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Explore and "where your watches go", as JSON for Frontarr and the apps.
// Frontarr asks with the owner's key and names the person it asks for, so
// each person's own permissions decide what they may do (see actAs).

func (s *Server) routesExploreAPI(admin *routeMux) {
	admin.HandleFunc("GET /api/explore/sources", s.apiExploreSources)
	admin.HandleFunc("GET /api/explore", s.apiExplore)
	admin.HandleFunc("GET /api/explore/scores", s.apiExploreScores)
	admin.HandleFunc("POST /api/explore/request", s.apiExploreRequest)
	admin.HandleFunc("POST /api/explore/watchlist", s.apiExploreWatchlist)
	admin.HandleFunc("GET /api/sync/status", s.apiSyncStatus)
	admin.HandleFunc("POST /api/sync/{name}/retry", s.apiSyncRetry)
	admin.HandleFunc("POST /api/frontarr/watched", s.frontarrWatched)
}

func (s *Server) apiExploreSources(w http.ResponseWriter, r *http.Request) {
	p := permsOf(r)
	srcs := s.eng.ExploreSources()
	if !p.can("watchlist") { // the Plex watchlist is the owner's own
		for i := range srcs {
			if srcs[i].ID == "plex" {
				srcs[i].Lists = []sinks.ExploreList{}
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"sources": srcs, "seerr": s.eng.SeerrReady(),
		"can": M{"request": p.can("download"), "ask": p.can("requests"), "watchlist": p.can("watchlist.edit")}})
}

// exploreItem is a title with whether it is on the watchlist here.
type exploreItem struct {
	sinks.ExploreItem
	OnWatchlist bool `json:"on_watchlist"`
}

// watchlistKeys are the ways a watchlist title can be recognised.
func watchlistKeys(kind, title string, year int, imdb string, tmdb, tvdb int) []string {
	var out []string
	if imdb != "" {
		out = append(out, kind+"|imdb|"+imdb)
	}
	if tmdb > 0 {
		out = append(out, kind+"|tmdb|"+strconv.Itoa(tmdb))
	}
	if tvdb > 0 {
		out = append(out, kind+"|tvdb|"+strconv.Itoa(tvdb))
	}
	if t := strings.ToLower(strings.TrimSpace(title)); t != "" && year > 0 {
		out = append(out, kind+"|name|"+t+"|"+strconv.Itoa(year))
	}
	return out
}

func (s *Server) apiExplore(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	seesWatchlist := permsOf(r).can("watchlist")
	if q.Get("source") == "plex" && strings.TrimSpace(q.Get("q")) == "" && !seesWatchlist {
		jsonFail(w, http.StatusForbidden, "The watchlist isn't shared with you.")
		return
	}
	items, err := s.eng.Explore(ctx, q.Get("source"), q.Get("list"), q.Get("kind"), q.Get("q"), page)
	switch {
	case errors.Is(err, sinks.ErrNoExplore):
		jsonFail(w, http.StatusNotFound, "There is no such list.")
		return
	case errors.Is(err, core.ErrExploreNotReady):
		jsonFail(w, http.StatusConflict, strings.TrimPrefix(err.Error(), core.ErrExploreNotReady.Error()+": "))
		return
	case err != nil:
		s.log.Warn("explore", "source", q.Get("source"), "err", err)
		jsonFail(w, http.StatusBadGateway, "That service didn't answer. Try again in a moment.")
		return
	}
	on := map[string]bool{}
	if wl, err := s.st.WatchItemsPlain(ctx, 0); err == nil && seesWatchlist {
		for _, it := range wl {
			for _, k := range watchlistKeys(it.Kind, it.Title, it.Year, it.IMDB, it.TMDB, it.TVDB) {
				on[k] = true
			}
		}
	}
	out := make([]exploreItem, 0, len(items))
	for _, it := range items {
		x := exploreItem{ExploreItem: it}
		for _, k := range watchlistKeys(it.Kind, it.Title, it.Year, it.IMDB, it.TMDB, it.TVDB) {
			x.OnWatchlist = x.OnWatchlist || on[k]
		}
		out = append(out, x)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"items": out, "more": len(items) >= 20 && q.Get("q") == ""})
}

func (s *Server) apiExploreScores(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tmdb, _ := strconv.Atoi(q.Get("tmdb"))
	imdb := strings.TrimSpace(q.Get("imdb"))
	if imdb != "" && !strings.HasPrefix(imdb, "tt") {
		imdb = ""
	}
	writeJSON(w, M{"scores": s.eng.ExploreScores(r.Context(), q.Get("kind"), imdb, tmdb)})
}

// exploreTitle is a title named by Frontarr or an app.
type exploreTitle struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Year  int    `json:"year"`
	IMDB  string `json:"imdb"`
	TMDB  int    `json:"tmdb"`
	TVDB  int    `json:"tvdb"`
}

func (s *Server) apiExploreRequest(w http.ResponseWriter, r *http.Request) {
	var in exploreTitle
	if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in) != nil || strings.TrimSpace(in.Title) == "" {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	msg, err := s.eng.RequestTitleInSeerr(r.Context(), in.Kind, strings.TrimSpace(in.Title), in.Year, in.IMDB, in.TMDB)
	if err != nil {
		jsonFail(w, http.StatusBadRequest, "Not requested: "+err.Error()+".")
		return
	}
	writeJSON(w, M{"ok": true, "message": msg + "."})
}

// apiExploreWatchlist adds a title to the watchlist here or takes it off.
// The watchlist's own push to Plex stays add-only (see plex_watchlist.go).
func (s *Server) apiExploreWatchlist(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Op string `json:"op"`
		exploreTitle
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in) != nil || (in.Op != "add" && in.Op != "remove") {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	it := store.WatchItem{Kind: in.Kind, Title: strings.TrimSpace(in.Title), Year: in.Year, IMDB: in.IMDB, TMDB: in.TMDB, TVDB: in.TVDB, Source: "explore"}
	changed, err := s.st.ApplyWatchEvent(r.Context(), 0, in.Op, it, time.Now().Unix())
	if err != nil {
		jsonFail(w, http.StatusBadRequest, "Not changed: "+err.Error()+".")
		return
	}
	writeJSON(w, M{"ok": true, "changed": changed, "on_watchlist": in.Op == "add"})
}

// ---------- where your watches go ----------

type syncService struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Connected bool   `json:"connected"`
	Problem   string `json:"problem,omitempty"`
	Takes     string `json:"takes"` // "films and episodes", "music", "anime"
	// For people who may manage Sync:
	Waiting   int64  `json:"waiting,omitempty"`
	Failed    int64  `json:"failed,omitempty"`
	Sent      int64  `json:"sent,omitempty"`
	LastSent  int64  `json:"last_sent,omitempty"`
	LastError string `json:"last_error,omitempty"`
}

func sinkTakes(sk sinks.Sink) string {
	if kf, ok := sk.(sinks.KindFilter); ok && kf.Takes(model.Track) && !kf.Takes(model.Movie) {
		return "music"
	}
	if sk.Kind() == "anilist" || sk.Kind() == "myanimelist" {
		return "anime"
	}
	return "films and episodes"
}

// apiSyncStatus says where plays go from here, and whether this person's
// own plays are sent. Totals and errors are for people who may manage Sync.
func (s *Server) apiSyncStatus(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), permsOf(r)
	stats, err := s.st.OutboxStats(ctx)
	if err != nil {
		jsonFail(w, http.StatusInternalServerError, "could not read the queue")
		return
	}
	manage := p.can("sync")
	out := []syncService{}
	for _, sk := range s.eng.Sinks() {
		if sk.Kind() == "relay" || sk.Kind() == "webhook" {
			continue // the owner's own plumbing, not a service to show people
		}
		row := syncService{Name: sk.Name(), Label: sk.Label(), Connected: sk.Ready(ctx), Takes: sinkTakes(sk)}
		if t, ok := sk.(sinks.Troubled); ok {
			row.Problem = t.Problem()
		}
		if st := stats[sk.Name()]; st != nil && manage {
			row.Waiting, row.Failed, row.Sent, row.LastSent = st.Pending, st.Failed, st.Sent, st.LastOK
			if row.Problem == "" {
				row.LastError = st.LastError
			}
		}
		out = append(out, row)
	}
	mine := p.plexUser
	isOwner := s.isOwner(ctx, p.user) || (p.user != "" && !s.authEnabled(ctx))
	if mine == "" && p.owner {
		mine = s.eng.OwnerPerson(ctx)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"services": out, "person": mine, "mine_sent": mine != "" && s.eng.SyncSendsFor(mine, isOwner), "manage": manage})
}

func (s *Server) apiSyncRetry(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.eng.Sink(name) == nil {
		jsonFail(w, http.StatusNotFound, "There is no such service.")
		return
	}
	n, err := s.st.RetryFailed(r.Context(), name)
	if err != nil {
		jsonFail(w, http.StatusInternalServerError, "could not start again")
		return
	}
	s.eng.Wake()
	writeJSON(w, M{"ok": true, "retrying": n})
}

// frontarrWatched takes a play someone finished in Frontarr. person is
// "owner" or a Plex name; only a name this app already keeps plays for is
// taken, so a misspelt name can never start a second history.
func (s *Server) frontarrWatched(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Person       string    `json:"person"`
		At           int64     `json:"at"`
		Progress     float64   `json:"progress"`
		Player       string    `json:"player"`
		SectionID    string    `json:"section_id"`
		SectionTitle string    `json:"section_title"`
		Kind         string    `json:"kind"`
		Title        string    `json:"title"`
		Year         int       `json:"year"`
		ShowTitle    string    `json:"show_title"`
		Season       int       `json:"season"`
		Episode      int       `json:"episode"`
		DurationS    int       `json:"duration_s"`
		IDs          model.IDs `json:"ids"`
		ShowIDs      model.IDs `json:"show_ids"`
		PlexGUID     string    `json:"plex_guid"`
		PlexKey      string    `json:"plex_key"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in) != nil {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	name, owner := "", false
	people, _ := s.people(ctx)
	if who := strings.TrimSpace(in.Person); who == "owner" {
		name, owner = s.eng.OwnerPerson(ctx), true
	} else if who != "" {
		if as, err := s.st.Accounts(ctx); err == nil {
			for _, a := range as {
				if !a.Disabled && a.PlexUser != "" && strings.EqualFold(a.PlexUser, who) {
					name = a.PlexUser
				}
			}
		}
		for _, x := range people {
			if name == "" && strings.EqualFold(x.Name, who) {
				name = x.Name
			}
		}
	}
	if name == "" {
		jsonFail(w, http.StatusConflict, "BackTrackarr keeps no plays under that name yet, so this one is left to Plex.")
		return
	}
	play := core.FrontarrPlay{User: name, Owner: owner, Progress: in.Progress, Player: strings.TrimSpace(in.Player),
		SectionID: in.SectionID, SectionTitle: in.SectionTitle,
		Media: model.Media{Kind: in.Kind, Title: strings.TrimSpace(in.Title), Year: in.Year, ShowTitle: strings.TrimSpace(in.ShowTitle),
			Season: in.Season, Episode: in.Episode, DurationS: in.DurationS, IDs: in.IDs, ShowIDs: in.ShowIDs, PlexGUID: in.PlexGUID, PlexKey: in.PlexKey}}
	if in.At > 0 {
		play.At = time.Unix(in.At, 0)
	}
	res, err := s.eng.FrontarrWatched(ctx, play)
	if err != nil {
		jsonFail(w, http.StatusBadRequest, "Not taken: "+err.Error()+".")
		return
	}
	writeJSON(w, M{"ok": true, "result": res, "sent_on": res == core.FrontarrRecorded && s.eng.SyncSendsFor(name, owner) &&
		!s.eng.IsPrivateSection(in.SectionTitle, in.SectionID)})
}
