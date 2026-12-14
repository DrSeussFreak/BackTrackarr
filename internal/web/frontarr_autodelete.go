package web

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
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
		}
		out = append(out, row)
	}
	people := s.knownUsers(ctx)
	if people == nil {
		people = []string{}
	}
	writeJSON(w, map[string]any{"on": s.eng.AutoDeleteOn(ctx), "people": people, "names": shownNames(),
		"default_wait": s.eng.AutoDeleteOptions(ctx).NewWaitMinutes(), "rules": out})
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
