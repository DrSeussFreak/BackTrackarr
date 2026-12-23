package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Auto-delete, set from Frontarr: a title's rule, read and saved here, and
// carried out by BackTrackarr as if it had been set on its own page.

type frontarrRule struct {
	Instance    string   `json:"instance"`
	ArrID       int64    `json:"arr_id"`
	Title       string   `json:"title"`
	Year        int      `json:"year"`
	Enabled     bool     `json:"enabled"`
	Users       []string `json:"users"`
	WaitMinutes int      `json:"wait_minutes"`
	Tagged      bool     `json:"tagged"`
	// WholeSeries: remove the whole show once every episode is watched and
	// the show has ended. Left out when saving, it stays as it was.
	WholeSeries *bool `json:"whole_series,omitempty"`
	// KeepLast: a show's newest episodes that always stay. Left out when
	// saving, it stays as it was.
	KeepLast *int `json:"keep_last,omitempty"`
}

type frontarrWaiting struct {
	Key  string `json:"key"`
	Item string `json:"item"`
	Due  int64  `json:"due"`
	Kept bool   `json:"kept"`
}

// frontarrTitleWaiting is one title's files that will go, or are kept.
func (s *Server) frontarrTitleWaiting(ctx context.Context, instance string, arrID int64) ([]frontarrWaiting, store.DeleteRule, error) {
	rule, err := s.st.DeleteRuleOf(ctx, instance, arrID)
	if err != nil {
		return nil, rule, errors.New("that title is no longer in Sonarr or Radarr")
	}
	out := []frontarrWaiting{}
	kept, err := s.st.PendingFor(ctx, rule.Instance, rule.Title)
	if err != nil {
		return nil, rule, err
	}
	for _, p := range kept {
		if p.Kept {
			out = append(out, frontarrWaiting{p.Key, p.Item, p.DueAt, true})
		}
	}
	will, err := s.eng.TitleWaiting(ctx, rule)
	if err != nil {
		return nil, rule, errors.New("couldn't read it from " + rule.Instance)
	}
	for _, c := range will {
		out = append(out, frontarrWaiting{c.Key, c.Item, c.DueAt, false})
	}
	return out, rule, nil
}

func (s *Server) frontarrWaitingList(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("arr_id"), 10, 64)
	files, _, err := s.frontarrTitleWaiting(r.Context(), r.URL.Query().Get("instance"), id)
	if err != nil {
		jsonFail(w, http.StatusBadGateway, "Not known now: "+err.Error()+".")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"on": s.eng.AutoDeleteOn(r.Context()), "files": files})
}

// frontarrKeep keeps one of a title's files that would go, or lets a kept
// one go again. Only files on that title's own list can be named.
func (s *Server) frontarrKeep(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Instance string `json:"instance"`
		ArrID    int64  `json:"arr_id"`
		Key      string `json:"key"`
		Keep     bool   `json:"keep"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil || in.Key == "" {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	files, rule, err := s.frontarrTitleWaiting(r.Context(), in.Instance, in.ArrID)
	if err != nil {
		jsonFail(w, http.StatusBadGateway, "Not saved: "+err.Error()+".")
		return
	}
	i := slices.IndexFunc(files, func(f frontarrWaiting) bool { return f.Key == in.Key })
	switch {
	case i < 0:
		jsonFail(w, http.StatusNotFound, "That file isn't waiting to be deleted any more.")
		return
	case in.Keep && !files[i].Kept:
		err = s.eng.KeepFile(r.Context(), in.Key, rule.Instance, rule.Title, files[i].Item)
	case !in.Keep && files[i].Kept:
		err = s.eng.AllowFile(r.Context(), in.Key)
	}
	if err != nil {
		jsonFail(w, http.StatusBadRequest, "Not saved: "+err.Error()+".")
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) frontarrAutoDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	kind := q.Get("kind")
	if kind == "show" {
		kind = "series"
	}
	if kind != "series" && kind != "movie" {
		jsonFail(w, http.StatusBadRequest, "kind is movie or show")
		return
	}
	tmdb, _ := strconv.Atoi(q.Get("tmdb"))
	tvdb, _ := strconv.Atoi(q.Get("tvdb"))
	rules, err := s.st.DeleteRulesFor(ctx, kind, tmdb, tvdb, strings.TrimSpace(q.Get("imdb")))
	if err != nil {
		jsonFail(w, http.StatusInternalServerError, "could not read the rules")
		return
	}
	out := []frontarrRule{}
	for _, t := range rules {
		row := frontarrRule{Instance: t.Instance, ArrID: t.ArrID, Title: t.Title, Year: t.Year, Enabled: t.Enabled, Users: t.Users, WaitMinutes: t.GraceMinutes, Tagged: t.Tagged}
		if kind == "series" {
			whole := t.WholeSeries
			row.WholeSeries = &whole
			keep := t.KeepLast
			row.KeepLast = &keep
		}
		out = append(out, row)
	}
	people := s.knownUsers(ctx)
	if people == nil {
		people = []string{}
	}
	writeJSON(w, map[string]any{"on": s.eng.AutoDeleteOn(ctx), "people": people, "names": shownNames(),
		"default_wait": s.eng.AutoDeleteOptions(ctx).NewWaitMinutes(), "keep_in_playlists": s.eng.AutoDeleteOptions(ctx).KeepInPlaylists, "rules": out})
}

func (s *Server) frontarrAutoDeleteSave(w http.ResponseWriter, r *http.Request) {
	var in frontarrRule
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil || in.Instance == "" || in.ArrID <= 0 {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	ctx := r.Context()
	known := s.knownUsers(ctx)
	users := []string{}
	for _, u := range in.Users {
		if slices.Contains(known, u) && !slices.Contains(users, u) {
			users = append(users, u)
		}
	}
	if in.WaitMinutes < 0 || in.WaitMinutes > 365*24*60 {
		jsonFail(w, http.StatusBadRequest, "the wait is out of range")
		return
	}
	if (in.Enabled || (in.WholeSeries != nil && *in.WholeSeries)) && len(users) == 0 {
		jsonFail(w, http.StatusBadRequest, "Choose who has to watch it first.")
		return
	}
	var err error
	if in.KeepLast != nil { // first, so the rule is never on without it
		if err = s.st.SetDeleteKeepLast(ctx, in.Instance, in.ArrID, *in.KeepLast); err != nil {
			jsonFail(w, http.StatusBadRequest, "Not saved: "+err.Error())
			return
		}
	}
	if in.WholeSeries != nil {
		err = s.st.SaveDeleteRuleWhole(ctx, in.Instance, in.ArrID, users, in.Enabled, *in.WholeSeries, in.WaitMinutes)
	} else {
		err = s.st.SaveDeleteRule(ctx, in.Instance, in.ArrID, users, in.Enabled, in.WaitMinutes)
	}
	if err != nil {
		jsonFail(w, http.StatusBadRequest, "Not saved: "+err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
