package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// App updates: newer containers for the *arr apps, per app automatic, after
// a yes, or not at all.

func (s *Server) registerAppUpdates(admin *routeMux) {
	admin.HandleFunc("GET /updates", s.updatesPage)
	admin.HandleFunc("POST /updates/app", s.updatesApp)
	admin.HandleFunc("POST /updates/go", s.updatesGo)
	admin.HandleFunc("POST /updates/check", s.updatesCheck)
	admin.HandleFunc("POST /updates/trust", s.updatesTrust)
	admin.HandleFunc("POST /updates/connect", s.updatesConnect)
}

// updatesConnect tries Portainer's address and token, and saves them when it
// answers. Its own certificate is then shown to be trusted.
func (s *Server) updatesConnect(w http.ResponseWriter, r *http.Request) {
	addr, token := strings.TrimRight(strings.TrimSpace(r.FormValue("address")), "/"), strings.TrimSpace(r.FormValue("token"))
	if addr == "" || token == "" {
		s.flash(w, r, "/updates", "Fill in both the address and the access token.")
		return
	}
	if !strings.Contains(addr, "://") {
		if strings.HasSuffix(addr, ":9000") { // Portainer's port without a certificate
			addr = "http://" + addr
		} else {
			addr = "https://" + addr
		}
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		s.flash(w, r, "/updates", "That address doesn't look right. It's the one you open Portainer at, such as https://192.168.1.20:9443.")
		return
	}
	addr = strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/") // without the page they copied it from
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	err = s.eng.TryPortainer(ctx, addr, token)
	var own *core.ErrOwnCert
	if err != nil && !errors.As(err, &own) {
		s.flash(w, r, "/updates", "Not connected: "+err.Error()+".")
		return
	}
	if err := s.saveSettings(r.Context(), map[string]string{"PORTAINER_URL": addr, "PORTAINER_API_KEY": token}, nil); err != nil {
		s.fail(w, err)
		return
	}
	if own != nil {
		back(w, r, "/updates?cert="+own.Fingerprint)
		return
	}
	s.startUpdateCheck()
	s.flash(w, r, "/updates", "Portainer is connected. Looking for updates now; reload in a moment.")
}

func (s *Server) updatesPage(w http.ResponseWriter, r *http.Request) {
	apps := s.eng.AppUpdates(r.Context())
	ready, busy := 0, false
	var checked int64
	for _, a := range apps {
		if a.Ready() && a.Problem == "" && a.Mode != core.UpdateOff && a.Approved == "" && a.Doing == "" {
			ready++
		}
		busy = busy || a.Doing != "" || a.Approved != "" && a.Waiting == ""
		checked = max(checked, a.Checked)
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "updates", M{"Title": "App updates", "Nav": "updates", "Flash": takeFlash(w, r), "Apps": apps, "ReadyCount": ready,
		"Connected": s.eng.PortainerSet(), "Address": config.Value("PORTAINER_URL"), "Refresh": busy, "Checked": checked,
		"Cert": r.URL.Query().Get("cert")})
}

func (s *Server) updatesApp(w http.ResponseWriter, r *http.Request) {
	slot := r.FormValue("slot")
	if err := s.eng.SetAppUpdate(r.Context(), slot, core.AppUpdateChoice{Mode: r.FormValue("mode"), Container: r.FormValue("container")}); err != nil {
		s.flash(w, r, "/updates", "Not saved: "+err.Error()+".")
		return
	}
	msg := "Saved."
	switch r.FormValue("mode") {
	case core.UpdateAuto:
		msg = "Saved. It updates by itself from now on, when it isn't busy."
	case core.UpdateOff:
		msg = "Saved. It won't be checked or updated."
	default:
		msg = "Saved. It waits for you to press Update."
	}
	// Look again with the new choice; the page shows it when it's done.
	if s.eng.PortainerSet() {
		s.startUpdateCheck()
	}
	s.flash(w, r, "/updates", msg)
}

func (s *Server) updatesGo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.FormValue("all") == "1" {
		n := 0
		for _, a := range s.eng.AppUpdates(ctx) {
			if a.Ready() && a.Problem == "" && a.Mode != core.UpdateOff && a.Approved == "" && s.eng.ApproveUpdate(ctx, a.Slot, true) == nil {
				n++
			}
		}
		if n == 0 {
			s.flash(w, r, "/updates", "Nothing is ready to update.")
			return
		}
		s.flash(w, r, "/updates", "Updating one at a time. An app that is busy goes when it's free.")
		return
	}
	yes := r.FormValue("cancel") != "1"
	if err := s.eng.ApproveUpdate(ctx, r.FormValue("slot"), yes); err != nil {
		s.flash(w, r, "/updates", "Not updated: "+err.Error()+".")
		return
	}
	if !yes {
		s.flash(w, r, "/updates", "Cancelled. It won't be updated until you press Update.")
		return
	}
	s.flash(w, r, "/updates", "Updating. If the app is busy, it goes as soon as it's free.")
}

func (s *Server) startUpdateCheck() bool {
	return s.eng.Jobs.Start(s.eng.Context(), "check for app updates", func(ctx context.Context, _ func(string)) error {
		return s.eng.CheckAppUpdates(ctx)
	})
}

func (s *Server) updatesCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	err := s.eng.CheckAppUpdates(ctx)
	var own *core.ErrOwnCert
	switch {
	case errors.As(err, &own):
		back(w, r, "/updates?cert="+own.Fingerprint)
	case errors.Is(err, context.DeadlineExceeded):
		s.startUpdateCheck()
		s.flash(w, r, "/updates", "Still looking. Reload this page in a minute.")
	case err != nil:
		s.flash(w, r, "/updates", "Couldn't check: "+err.Error()+".")
	default:
		s.flash(w, r, "/updates", "Checked.")
	}
}

func (s *Server) updatesTrust(w http.ResponseWriter, r *http.Request) {
	if err := s.eng.TrustPortainerCert(r.Context(), r.FormValue("cert")); err != nil {
		s.flash(w, r, "/updates", "Not saved: "+err.Error()+".")
		return
	}
	s.startUpdateCheck()
	s.flash(w, r, "/updates", "Trusted. Looking for updates now; reload in a moment.")
}
