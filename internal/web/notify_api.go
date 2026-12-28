package web

import (
	"net/http"
	"strconv"
)

// The phone app's notices: the same ones that go to Discord, read by the
// app every quarter of an hour and shown as Android notifications. A kind
// muted or paused, and a notice dismissed, stays quiet on the phone too.
// Tapping one opens its page in the notification center (Page).

type apiNotice struct {
	ID          int64  `json:"id"`
	At          int64  `json:"at"`
	Title       string `json:"title"`
	From        string `json:"from"`
	Kind        string `json:"kind,omitempty"` // the kind, in its app's words
	Description string `json:"description,omitempty"`
	Page        string `json:"page"`          // its page here: dismiss, pause or mute
	URL         string `json:"url,omitempty"` // what it is about, here
	Silent      bool   `json:"silent,omitempty"`
}

func (s *Server) apiNotices(w http.ResponseWriter, r *http.Request) {
	ctx := s.eng.NoticeLook(r.Context())
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	out := struct {
		Notices []apiNotice `json:"notices"`
		Last    int64       `json:"last"`
	}{Notices: []apiNotice{}}
	if all := s.eng.RecentNotices(ctx); len(all) > 0 {
		out.Last = all[0].ID // counting what isn't shown, so the phone never goes back
	}
	for _, l := range s.noticesFor(ctx, permsOf(r)) { // newest first, as this person may see them
		if l.ID <= after || len(out.Notices) >= 20 {
			continue
		}
		if l.Status == "paused" || l.Dismissed {
			continue
		}
		k, known := s.eng.KindInfo(ctx, l.Mute)
		if known && (k.Muted || k.Paused) && !l.Critical {
			continue
		}
		n := apiNotice{ID: l.ID, At: l.At, Title: l.Title, From: l.From, Description: l.Description, URL: l.URL,
			Page: "/notices/" + strconv.FormatInt(l.ID, 10), Silent: l.Silent || k.Silent}
		if known {
			n.From, n.Kind = k.App, k.Label
		}
		out.Notices = append(out.Notices, n)
	}
	writeJSON(w, out)
}
