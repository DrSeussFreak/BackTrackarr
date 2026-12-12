package web

import (
	"net/http"
	"sort"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
)

// settingApps is every app named beside a setting on the page, by name.
func settingApps(groups []settingGroup) []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range groups {
		for _, r := range g.Rows {
			if !seen[r.App] {
				seen[r.App] = true
				out = append(out, r.App)
			}
		}
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a]) < strings.ToLower(out[b]) })
	return out
}

// settingsAppRemove disconnects one app: its settings are cleared, its sign-in
// is forgotten and anything still queued for it is dropped. History and
// everything else it brought in stays.
func (s *Server) settingsAppRemove(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.FormValue("app")
	var app *config.Connected
	for _, c := range config.ConnectedApps() {
		if c.ID == id {
			app = &c
			break
		}
	}
	if app == nil {
		s.flash(w, r, "/settings", "That app is already removed.")
		return
	}
	if app.Fixed {
		s.flash(w, r, "/settings", app.Name+" can't be removed here. Change it on Setup.")
		return
	}
	if config.IgnoreSaved() {
		s.flash(w, r, "/settings", "Nothing was removed: SETTINGS_IGNORE is on, so saved settings aren't being used.")
		return
	}
	if id == "gdrive" {
		if err := s.eng.DriveDisconnect(ctx); err != nil {
			s.fail(w, err)
			return
		}
	}
	if a, ok := s.eng.Sink(id).(sinks.Authorizer); ok {
		if err := a.Disconnect(ctx); err != nil {
			s.fail(w, err)
			return
		}
		s.mu.Lock()
		delete(s.auth, id)
		s.mu.Unlock()
	}
	set, remove := app.Removal()
	if err := s.saveSettings(ctx, set, remove); err != nil {
		s.fail(w, err)
		return
	}
	// Webhook addresses are dropped when the app reloads (DropOrphanSends).
	if err := s.st.DropSends(ctx, id); err != nil {
		s.log.Warn("couldn't drop queued sends", "app", id, "err", err)
	}
	s.log.Info("app removed", "app", id)
	s.applySettings(w, r, app.Name+" is removed. History it already brought in is still here.")
}
