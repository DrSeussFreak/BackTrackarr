package web

import (
	"context"
	"net/http"
	"strconv"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

const (
	jobReadPlex = "archive ← plex"
	jobReadArr  = "archive ← sonarr/radarr"
)

type refreshJob struct {
	Name    string `json:"name"`
	State   string `json:"state"` // running | done | failed | stopped | paused | queued
	Message string `json:"message,omitempty"`
	Error   string `json:"error,omitempty"`
	At      int64  `json:"at"` // its last news
}

type refreshState struct {
	Running    bool         `json:"running"`
	FinishedAt int64        `json:"finished_at"` // 0 while it runs, or when it never did
	Jobs       []refreshJob `json:"jobs"`
	Started    *bool        `json:"started,omitempty"` // the answer to POST: false when it was already running
}

// refreshNow says how the last reading of Plex and the *arr apps went. The
// job list starts empty after a restart; the time Plex was read is kept.
func (s *Server) refreshNow(ctx context.Context) refreshState {
	out := refreshState{Jobs: []refreshJob{}}
	for _, j := range s.eng.Jobs.List() {
		if j.Name != jobReadPlex && j.Name != jobReadArr {
			continue
		}
		out.Jobs = append(out.Jobs, refreshJob{Name: j.Name, State: j.State, Message: j.Message, Error: j.Err, At: j.Updated.Unix()})
		out.Running = out.Running || j.State == core.JobRunning
		out.FinishedAt = max(out.FinishedAt, j.Updated.Unix())
	}
	if out.Running {
		out.FinishedAt = 0
	} else if out.FinishedAt == 0 {
		v, _ := s.st.GetKV(ctx, "plex_archive_at")
		out.FinishedAt, _ = strconv.ParseInt(v, 10, 64)
	}
	return out
}

func (s *Server) frontarrRefreshState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.refreshNow(r.Context()))
}

// frontarrRefresh brings the copy of Plex and of the *arr apps up to date, as
// the Library page's buttons do. They are only read: nothing is scanned or
// changed there. It answers at once; a reading already going on is left alone.
func (s *Server) frontarrRefresh(w http.ResponseWriter, r *http.Request) {
	arr := len(s.cfg.Arr) > 0
	if !s.eng.HasPlex() && !arr {
		jsonFail(w, http.StatusConflict, "BackTrackarr has neither Plex nor Sonarr or Radarr connected.")
		return
	}
	started := false
	if s.eng.HasPlex() {
		started = s.eng.Jobs.Start(s.eng.Context(), jobReadPlex, func(ctx context.Context, report func(string)) error {
			return s.eng.ArchivePlex(ctx, false, report)
		})
	}
	if arr {
		started = s.eng.Jobs.Start(s.eng.Context(), jobReadArr, s.eng.ArchiveArr) || started
	}
	out := s.refreshNow(r.Context())
	out.Started = &started
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if started {
		w.WriteHeader(http.StatusAccepted)
	}
	writeJSON(w, out)
}
