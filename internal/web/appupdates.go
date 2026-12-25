package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// App updates: everything Portainer runs, with its versions; each container
// is updated automatically, after a yes, or not at all.

func (s *Server) registerAppUpdates(admin *routeMux) {
	admin.HandleFunc("GET /updates", s.updatesPage)
	admin.HandleFunc("POST /updates/app", s.updatesApp)
	admin.HandleFunc("POST /updates/go", s.updatesGo)
	admin.HandleFunc("POST /updates/check", s.updatesCheck)
	admin.HandleFunc("POST /updates/trust", s.updatesTrust)
	admin.HandleFunc("POST /updates/connect", s.updatesConnect)
	admin.HandleFunc("POST /updates/switch", s.updatesSwitch)
	admin.HandleFunc("GET /updates/backup", s.updatesBackup)
}

// updatesSwitch answers the page's one question about what was set to ask or
// off before automatic was the normal setting.
func (s *Server) updatesSwitch(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	var slots []string
	msg := "Left as they are. You can change each one below."
	if r.PostForm.Get("answer") == "auto" {
		slots, msg = r.PostForm["slot"], "Saved. They update by themselves from now on."
	}
	if err := s.eng.AnswerOldChoices(r.Context(), slots); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/updates", msg)
}

// updatesBackup downloads a database's backup.
func (s *Server) updatesBackup(w http.ResponseWriter, r *http.Request) {
	name, sent := r.FormValue("file"), false
	err := s.eng.ReadDatabaseBackup(name, func(f io.Reader) error {
		sent = true
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+strings.TrimSuffix(name, store.SealedExt)+`"`)
		_, err := io.Copy(w, f)
		return err
	})
	if err != nil && !sent {
		http.NotFound(w, r)
	} else if err != nil {
		s.log.Warn("database backup download", "err", err)
	}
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
	s.startUpdateCheck() // it also finds a certificate to trust, and the page asks
	s.flash(w, r, "/updates", "Portainer is connected. Looking at every container; this page fills in by itself.")
}

// updateRow is one line of the page's list.
type updateRow struct {
	core.UpdateUnit
	Parts []updateRow // the apps of a stack that has several
	Group string      // "ready", "ok", "other": what the filter shows
	New   string      // the version it can get
}

// Title is what the list shows it as: a stack by the stack's own name.
func (u updateRow) Title() string {
	if u.IsStack() && u.Stack != "" {
		return u.Stack
	}
	return u.Name
}

// AppLine is the app inside a stack of one, "" when it is named like the stack.
func (u updateRow) AppLine() string {
	if strings.EqualFold(u.Name, u.Title()) {
		return ""
	}
	return u.Name
}

// updateServer is one server's part of the list.
type updateServer struct {
	Name                 string
	Rows                 []updateRow
	Stacks, Alone, Ready int
}

// byServer splits the list by server, both in alphabetical order. Apps that
// weren't found on any server come last.
func byServer(rows []updateRow) []updateServer {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if (a.Server == "") != (b.Server == "") {
			return b.Server == ""
		}
		if !strings.EqualFold(a.Server, b.Server) {
			return strings.ToLower(a.Server) < strings.ToLower(b.Server)
		}
		return strings.ToLower(a.Title()) < strings.ToLower(b.Title())
	})
	var l []updateServer
	for _, r := range rows {
		if len(l) == 0 || !strings.EqualFold(l[len(l)-1].Name, r.Server) {
			l = append(l, updateServer{Name: r.Server})
		}
		s := &l[len(l)-1]
		s.Rows = append(s.Rows, r)
		if r.IsStack() {
			s.Stacks++
		} else {
			s.Alone++
		}
		if r.Group == "ready" {
			s.Ready++
		}
	}
	return l
}

// newVersion is the version an update brings, "" when the image doesn't say.
func newVersion(a core.AppUpdate) string {
	switch {
	case !a.Ready():
		return ""
	case a.Offered != "":
		return a.Offered
	case a.Latest != a.Version:
		return a.Latest
	}
	return ""
}

func (s *Server) updatesPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	apps, parts, look := s.eng.UpdateUnits(ctx), s.eng.PortainerParts(ctx), s.eng.UpdateCheckState()
	ready, offers, busy := 0, 0, look.Running
	var checked int64
	rows := make([]updateRow, 0, len(apps))
	for _, a := range apps {
		row := updateRow{UpdateUnit: a, Group: "ok"}
		if a.Many() {
			for _, m := range a.Apps {
				part := updateRow{UpdateUnit: core.UpdateUnit{AppUpdate: m}}
				part.New = newVersion(m)
				row.Parts = append(row.Parts, part)
			}
		}
		stopped := a.State != "" && a.State != "running"
		if a.Ready() {
			row.New = newVersion(a.AppUpdate)
		}
		switch {
		case a.Doing != "" || a.Ready() && a.Problem == "" && !stopped:
			row.Group = "ready"
			ready++
		case a.Problem != "" || stopped || a.Checked == 0 || a.CanRedeploy():
			row.Group = "other"
		}
		if a.CanUpdate() && a.Approved == "" && a.Doing == "" && forAll(a) {
			offers++
		}
		busy = busy || a.Doing != "" || a.Approved != "" && a.Waiting == ""
		checked = max(checked, a.Checked)
		rows = append(rows, row)
	}
	servers := byServer(rows)
	sort.SliceStable(parts, func(i, j int) bool { // Portainer itself first
		if parts[i].Agent != parts[j].Agent {
			return !parts[i].Agent
		}
		return parts[i].Agent && strings.ToLower(parts[i].Name) < strings.ToLower(parts[j].Name)
	})
	partsReady := 0
	for _, p := range parts {
		if p.Ready {
			partsReady++
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "updates", M{"Title": "App updates", "Nav": "updates", "Flash": takeFlash(w, r), "Rows": rows, "Servers": servers, "Parts": parts,
		"PartsReady": partsReady, "ReadyCount": ready, "Offers": offers, "Connected": s.eng.PortainerSet(), "Address": config.Value("PORTAINER_URL"),
		"Old": s.eng.OldChoices(ctx), "Backups": s.databaseBackups(),
		"Refresh": busy, "Look": look, "Checked": checked})
}

// forAll: Update all takes it. What needs care is left for its own time, or its own yes.
func forAll(u core.UpdateUnit) bool { return u.Care() == "" && u.Hold == "" }

type databaseBackup struct {
	core.DatabaseBackup
	Size string
}

func (s *Server) databaseBackups() (out []databaseBackup) {
	for _, b := range s.eng.DatabaseBackups() {
		out = append(out, databaseBackup{b, size(b.Size)})
	}
	return out
}

func (s *Server) updatesApp(w http.ResponseWriter, r *http.Request) {
	switch r.FormValue("mode") {
	case core.UpdateAuto, core.UpdateAsk, core.UpdateOff:
	default:
		http.Error(w, "unknown choice", http.StatusBadRequest)
		return
	}
	slot, moved := r.FormValue("slot"), false
	app := r.FormValue("app") // whose container it is, when that app is updated with its stack
	if app == "" {
		app = slot
	}
	for _, a := range s.eng.AppUpdates(r.Context()) {
		if a.Slot != app || a.Chosen == r.FormValue("container") {
			continue
		}
		moved = true
		if app != slot {
			if err := s.eng.SetAppUpdate(r.Context(), app, core.AppUpdateChoice{Mode: a.Mode, Container: r.FormValue("container")}); err != nil {
				s.flash(w, r, "/updates", "Not saved: "+err.Error()+".")
				return
			}
		}
	}
	if err := s.eng.SetAppUpdate(r.Context(), slot, core.AppUpdateChoice{Mode: r.FormValue("mode"), Container: r.FormValue("container")}); err != nil {
		s.flash(w, r, "/updates", "Not saved: "+err.Error()+".")
		return
	}
	msg := "Saved."
	switch r.FormValue("mode") {
	case core.UpdateAuto:
		msg = "Saved. It updates by itself from now on, when it isn't busy."
	case core.UpdateAsk:
		msg = "Saved. It waits for you to press Update."
	case core.UpdateOff:
		msg = "Saved. It won't be updated, and you won't get notices about it."
	}
	// Another container was chosen: look again; the page shows it when done.
	if moved && s.eng.PortainerSet() {
		s.startUpdateCheck()
	}
	s.flash(w, r, "/updates", msg)
}

// stillChecking answers Update when the look at Portainer isn't done, so
// what is ready isn't known yet.
const stillChecking = "Still checking for updates, so nothing was updated. Press Update again when the check is done."

func (s *Server) updatesGo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.FormValue("all") == "1" {
		n := 0
		for _, a := range s.eng.UpdateUnits(ctx) {
			if a.CanUpdate() && a.Approved == "" && forAll(a) && s.eng.ApproveUpdate(ctx, a.Slot, true) == nil {
				n++
			}
		}
		if n == 0 {
			if s.eng.UpdateCheckState().Running {
				s.flash(w, r, "/updates", stillChecking)
				return
			}
			s.flash(w, r, "/updates", "Nothing is ready to update.")
			return
		}
		s.flash(w, r, "/updates", "Updating one at a time. An app that is busy goes when it's free.")
		return
	}
	yes := r.FormValue("cancel") != "1"
	if err := s.eng.ApproveUpdate(ctx, r.FormValue("slot"), yes); err != nil {
		if yes && s.eng.UpdateCheckState().Running {
			s.flash(w, r, "/updates", stillChecking)
			return
		}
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
	s.startUpdateCheck()
	s.flash(w, r, "/updates", "Looking at every container. This page fills in by itself.")
}

func (s *Server) updatesTrust(w http.ResponseWriter, r *http.Request) {
	if err := s.eng.TrustPortainerCert(r.Context(), r.FormValue("cert")); err != nil {
		s.flash(w, r, "/updates", "Not saved: "+err.Error()+".")
		return
	}
	s.startUpdateCheck()
	s.flash(w, r, "/updates", "Trusted. Looking at every container; this page fills in by itself.")
}
