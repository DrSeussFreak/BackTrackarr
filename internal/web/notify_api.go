package web

import (
	"net/http"
	"strconv"
)

// The phone app's notices: the same ones that go to Discord, read by the
// app every quarter of an hour and shown as Android notifications. A kind
// muted on Notifications stays quiet on the phone too.

type apiNotice struct {
	ID    int64  `json:"id"`
	At    int64  `json:"at"`
	Title string `json:"title"`
	From  string `json:"from"`
}

func (s *Server) apiNotices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	out := struct {
		Notices []apiNotice `json:"notices"`
		Last    int64       `json:"last"`
	}{Notices: []apiNotice{}}
	for _, l := range s.eng.RecentNotices(ctx) { // newest first
		out.Last = max(out.Last, l.ID)
		if l.ID <= after || len(out.Notices) >= 20 {
			continue
		}
		if _, muted, ok := s.eng.MuteInfo(ctx, l.Mute); ok && muted {
			continue
		}
		out.Notices = append(out.Notices, apiNotice{ID: l.ID, At: l.At, Title: l.Title, From: l.From})
	}
	writeJSON(w, out)
}
