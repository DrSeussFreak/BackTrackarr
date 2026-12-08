package web

import (
	"net/http"

	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
)

// syncCallback finishes a sign-in that sends the browser back here with a
// code, such as MyAnimeList's. The code is traded for a token at once and
// is never shown or logged.
func (s *Server) syncCallback(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	a, ok := s.eng.Sink(name).(sinks.CallbackAuthorizer)
	if !ok {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	msg := "Connected."
	if e := q.Get("error"); e != "" {
		msg = "The service didn't approve the connection: " + e
	} else if err := a.FinishAuth(r.Context(), q.Get("state"), q.Get("code")); err != nil {
		s.log.Warn("authorization callback failed", "sink", name, "err", err)
		msg = "Couldn't connect: " + err.Error()
	}
	s.flash(w, r, "/sync", msg)
}
