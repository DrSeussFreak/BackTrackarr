package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- how the link with Frontarr is doing ----
//
// One answer for the Health page, the Connections page and Frontarr itself:
// is it paired, does Frontarr answer (and at which address), what is it
// playing, and when did Frontarr last call here. After three checks in a row
// without an answer the alert at the top of every page says so, and it goes
// by itself when Frontarr is back.

type frontarrLink struct {
	Paired  bool   `json:"paired"`
	Reaches bool   `json:"reaches"`           // Frontarr answered the last check
	Using   string `json:"using,omitempty"`   // "home" or "away": the address that answered
	Home    string `json:"home,omitempty"`    // Frontarr's addresses as this app has them
	Away    string `json:"away,omitempty"`    //
	Problem string `json:"problem,omitempty"` // why it didn't answer, in plain words
	Server  string `json:"server,omitempty"`  // the Plex server Frontarr is on
	Playing int    `json:"playing"`           // streams Frontarr is playing now
	NoPlex  string `json:"no_plex,omitempty"` // Frontarr answers, but Plex doesn't answer it
	Heard   int64  `json:"heard"`             // when Frontarr last called here (0: not since paired)
	Checked int64  `json:"checked"`           // when this was worked out
	Since   int64  `json:"since,omitempty"`   // not answering since
	Moved   string `json:"moved,omitempty"`   // the last address change, if any
}

const (
	frontarrHeardKey  = "frontarr_heard"
	frontarrLinkFresh = time.Minute
	frontarrMisses    = 3 // checks in a row before the alert
)

var frontarrLinkState = struct {
	sync.Mutex
	last   frontarrLink
	heard  int64 // unix; 0 until loaded or heard
	saved  int64 // the value last written down
	loaded bool
	misses int
	since  int64
}{}

// frontarrHeard notes that Frontarr just called. It is written down at most
// every five minutes, so a restart doesn't forget it.
func (s *Server) frontarrHeard(ctx context.Context) {
	now := time.Now().Unix()
	l := &frontarrLinkState
	l.Lock()
	l.heard, l.loaded = now, true
	save := now-l.saved >= 300
	if save {
		l.saved = now
	}
	l.Unlock()
	if save {
		go func() { _ = s.st.SetKV(context.WithoutCancel(ctx), frontarrHeardKey, strconv.FormatInt(now, 10)) }()
	}
}

// frontarrCalls says whether a route is one only Frontarr calls with its key.
func frontarrCalls(pattern string) bool {
	switch pattern {
	case "GET /api/arr/shared", "POST /api/arr/shared", "POST /api/offline/sync", "GET /api/offline/allowed":
		return true
	}
	return strings.HasPrefix(pattern, "GET /api/frontarr/") || strings.HasPrefix(pattern, "POST /api/frontarr/")
}

// frontarrLinkNow works out the link's state, at most once a minute unless
// fresh is asked for.
func (s *Server) frontarrLinkNow(ctx context.Context, fresh bool) frontarrLink {
	l := &frontarrLinkState
	l.Lock()
	if !l.loaded {
		l.loaded = true
		if v, _ := s.st.GetKV(ctx, frontarrHeardKey); v != "" {
			l.heard, _ = strconv.ParseInt(v, 10, 64)
			l.saved = l.heard
		}
	}
	if !fresh && time.Since(time.Unix(l.last.Checked, 0)) < frontarrLinkFresh {
		out := l.last
		out.Heard = l.heard
		l.Unlock()
		return out
	}
	l.Unlock()

	out := frontarrLink{Home: s.frontarrHome(), Away: s.frontarrAway(), Checked: time.Now().Unix()}
	out.Paired = (out.Home != "" || out.Away != "") && s.frontarrKey() != ""
	if out.Paired {
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		var me struct {
			SignedIn bool   `json:"signedIn"`
			Server   string `json:"server"`
		}
		err := s.frontarrGet(c, "/api/me", &me)
		switch {
		case err != nil:
			out.Problem = err.Error() + "."
		case !me.SignedIn:
			out.Problem = "Frontarr didn't accept the key. Pair again from Frontarr."
		default:
			out.Reaches, out.Server = true, me.Server
			pairing.Lock()
			out.Using = pairing.using
			pairing.Unlock()
			var act struct {
				Streams []struct{} `json:"streams"`
				Problem string     `json:"problem"`
			}
			if s.frontarrGet(c, "/api/activity", &act) == nil {
				out.Playing, out.NoPlex = len(act.Streams), act.Problem
			}
		}
		cancel()
	} else if out.Home != "" || out.Away != "" {
		out.Problem = "Frontarr's address is set, but it gave no key. Pair again from Frontarr."
	}
	frontarrMoves.Lock()
	if frontarrMoves.last != "" {
		out.Moved = frontarrMoves.last + " (" + frontarrMoves.at.Format("Jan 2, 15:04") + ")"
	}
	frontarrMoves.Unlock()

	l.Lock()
	switch {
	case !out.Paired, out.Reaches:
		l.misses, l.since = 0, 0
	case l.since == 0:
		l.since = out.Checked
	}
	out.Since, out.Heard = l.since, l.heard
	l.last = out
	l.Unlock()
	return out
}

// frontarrWatch is the regular check: it counts the times in a row Frontarr
// didn't answer and raises or clears the alert.
func (s *Server) frontarrWatch(ctx context.Context) {
	st := s.frontarrLinkNow(ctx, true)
	l := &frontarrLinkState
	l.Lock()
	if st.Paired && !st.Reaches {
		l.misses++
	}
	misses := l.misses
	l.Unlock()
	msg := ""
	if st.Paired && !st.Reaches && misses >= frontarrMisses {
		msg = "Frontarr hasn't answered since " + time.Unix(st.Since, 0).Format("Jan 2, 15:04") + ". Plex and tracking carry on; Play in Frontarr and what Frontarr shows from here wait until it is back. See Health."
	}
	s.eng.SetAlert(ctx, "frontarr", msg)
}

// frontarrStatus tells Frontarr how the link looks from this side, so its
// Connections page can show both directions.
func (s *Server) frontarrStatus(w http.ResponseWriter, r *http.Request) {
	st := s.frontarrLinkNow(r.Context(), r.URL.Query().Get("fresh") != "")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, st)
}
