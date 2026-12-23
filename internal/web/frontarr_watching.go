package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// frontarrWatching keeps one person's "watching now" message in a Discord
// channel, for people who turned that on in Frontarr.
func (s *Server) frontarrWatching(w http.ResponseWriter, r *http.Request) {
	var in core.WatchStatus
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in) != nil || in.Who == "" || len(in.Who) > 40 {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	switch in.State {
	case "stopped":
	case "playing", "paused":
		if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Person) == "" {
			jsonFail(w, http.StatusBadRequest, "a status needs a person and a title")
			return
		}
	default:
		jsonFail(w, http.StatusBadRequest, "state is playing, paused or stopped")
		return
	}
	switch err := s.eng.SetWatchStatus(r.Context(), in); {
	case errors.Is(err, core.ErrNoChannel):
		jsonFail(w, http.StatusNotFound, "no such channel")
	case err != nil:
		jsonFail(w, http.StatusBadGateway, err.Error())
	default:
		writeJSON(w, map[string]bool{"ok": true})
	}
}
