package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The watchlist and lists, shared with Frontarr. They live here; Frontarr
// keeps a copy, reads them all again every few minutes (so it catches up
// after either was off), and sends each change made there as an event with
// the time it was made. The newest change to a title wins.

type frontarrList struct {
	ID    int64             `json:"id"`
	Name  string            `json:"name"`
	Items []store.WatchItem `json:"items"`
}

func (s *Server) frontarrLists(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ls, err := s.st.WatchLists(ctx)
	if err != nil {
		jsonFail(w, http.StatusInternalServerError, "could not read the lists")
		return
	}
	out := []frontarrList{{ID: 0, Name: "Watchlist"}}
	for _, l := range ls {
		out = append(out, frontarrList{ID: l.ID, Name: l.Name})
	}
	for i := range out {
		if out[i].Items, err = s.st.WatchItemsPlain(ctx, out[i].ID); err != nil {
			jsonFail(w, http.StatusInternalServerError, "could not read the lists")
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"lists": out})
}

func (s *Server) frontarrListNew(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name string }
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	id, err := s.st.CreateWatchList(r.Context(), in.Name, "frontarr")
	if err != nil {
		jsonFail(w, http.StatusBadRequest, "Not made: "+err.Error()+".")
		return
	}
	writeJSON(w, map[string]int64{"id": id})
}

// frontarrListEvent takes one change. A list deleted here answers gone, so
// Frontarr stops sending to it.
func (s *Server) frontarrListEvent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Op string `json:"op"`
		At int64  `json:"at"`
		store.WatchItem
	}
	if err != nil || id < 0 || json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in) != nil {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	changed, err := s.st.ApplyWatchEvent(r.Context(), id, in.Op, in.WatchItem, in.At)
	switch {
	case errors.Is(err, store.ErrNoWatchList):
		writeJSON(w, map[string]bool{"ok": true, "gone": true})
	case errors.Is(err, store.ErrNewerHere):
		s.log.Info("a title was changed here and in Frontarr; the newer change, made here, stays",
			"title", in.Title, "list", id, "frontarr", in.Op, "at", time.Unix(in.At, 0).Format(time.RFC3339))
		writeJSON(w, map[string]bool{"ok": true, "changed": false, "newer": true})
	case err != nil:
		jsonFail(w, http.StatusBadRequest, "Not changed: "+err.Error()+".")
	default:
		writeJSON(w, map[string]bool{"ok": true, "changed": changed})
	}
}
