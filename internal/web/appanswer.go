package web

import (
	"net/http"
	"strings"
)

// done answers one of the website's buttons that has nothing to say in the
// browser: the browser goes back to the page as before, and the apps (which
// ask for JSON, or post under /api) get {"ok":true,"message":msg} to show.
func done(w http.ResponseWriter, r *http.Request, to, msg string) {
	if appWants(r) {
		answerJSON(w, M{"ok": true, "message": msg})
		return
	}
	back(w, r, to)
}

// appWants says the request came from an app that reads JSON answers.
func appWants(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/") || wantsJSON(r)
}

// answerJSON sends an app answer that must never be cached.
func answerJSON(w http.ResponseWriter, v M) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, v)
}
