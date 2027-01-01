package web

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func (s *Server) routesHealth(admin *routeMux) {
	admin.HandleFunc("GET /health", s.healthPage)
	admin.HandleFunc("POST /health/check", s.healthCheckNow)
	admin.HandleFunc("POST /health/backups/check", s.healthVerifyBackups)
	admin.HandleFunc("POST /health/versions/tidy", s.healthTidyVersions)
	admin.HandleFunc("POST /health/standard", s.healthStandard)
	admin.HandleFunc("POST /health/backups/compress", s.healthCompressBackups)
	admin.HandleFunc("POST /health/backups/parts", s.healthBackupParts)
	admin.HandleFunc("POST /health/backups/restore-parts", s.healthRestoreParts)
}

func size(n int64) string {
	switch {
	case n < 0:
		return "unknown"
	case n >= 1<<30:
		return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB"
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
	}
	return strconv.FormatInt(max(n>>10, 1), 10) + " KB"
}

type backupRow struct {
	store.BackupFile
	SizeText, FormatText string
}

func (s *Server) healthPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	stats, _ := s.st.DBStats(ctx)
	var rows []backupRow
	for _, b := range s.st.Backups(ctx) {
		label := map[string]string{"standard": "Standard (7z, AES-256)", "encrypted": "BackTrackarr only (.btbak)", "plain": "Not encrypted"}[b.Format]
		rows = append(rows, backupRow{b, size(b.Size), label})
	}
	choice := s.st.BackupPartsChoice(ctx)
	chosen := map[string]bool{}
	for _, k := range choice {
		chosen[k] = true
	}
	rep := s.eng.LastHealth(ctx)
	others := s.eng.MoreArrHealth(ctx)
	data := M{"Title": "Health", "Nav": "health", "Flash": takeFlash(w, r), "Report": rep, "Others": others, "Backups": rows, "Damaged": s.st.BackupDamaged(ctx),
		"DriveOn": s.eng.DriveConnected(ctx), "DriveLast": s.eng.DriveLastUpload(ctx),
		"Size": size(stats.Size), "WAL": size(stats.WAL), "Free": size(stats.DiskFree), "Wasted": size(stats.Wasted()), "HasWaste": stats.Wasted() > 16<<20,
		"Encrypted": s.st.Encrypted(), "Standard": s.st.StandardBackups(ctx), "Cfg": s.cfg, "LastGood": s.eng.LastGoodBackup(ctx),
		"Jobs": s.eng.Jobs.List(), "Refresh": s.eng.Jobs.AnyRunning(), "OldBackups": len(s.st.OldUncompressedBackups()),
		"Parts": store.BackupParts, "Chosen": chosen, "Everything": len(choice) == 0, "ChoiceText": store.PartsText(choice)}
	if sp := s.eng.Space(ctx); sp != nil {
		data["Space"], data["SpaceSince"] = spaceRows(sp), sp.Since
	}
	if n, err := s.st.VersionCount(ctx); err == nil && n > 0 {
		data["Versions"] = n
	}
	if live := s.eng.PlexLive(); live.On {
		data["PlexLive"] = live
	}
	if fl := s.frontarrLinkNow(ctx, false); fl.Paired || fl.Problem != "" {
		data["Frontarr"] = fl
	}
	for _, j := range s.eng.Jobs.List() {
		if j.Name == "health check" && j.Running {
			data["Checking"] = true
		}
	}
	if rep != nil && rep.GrowthDay > 0 {
		sign := "+"
		g := rep.Growth
		if g < 0 {
			sign, g = "−", -g
		}
		data["Growth"] = core.Tidy(sign + size(g) + " in " + strconv.Itoa(rep.GrowthDay) + " days")
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "health", data)
}

// spaceRow is one line of "What takes the space".
type spaceRow struct{ Name, Size, Change string }

// spaceRows words the sizes, leaving out what takes next to nothing and
// changes too small to matter.
func spaceRows(r *core.SpaceReport) (out []spaceRow) {
	const small = 100 << 10
	for _, p := range r.Rows {
		if p.Bytes < small && max(p.Change, -p.Change) < small {
			continue
		}
		row := spaceRow{Name: p.Name, Size: size(p.Bytes)}
		switch {
		case p.Change >= small:
			row.Change = "+" + size(p.Change)
		case p.Change <= -small:
			row.Change = "−" + size(-p.Change)
		}
		out = append(out, row)
	}
	return out
}

func (s *Server) healthCheckNow(w http.ResponseWriter, r *http.Request) {
	s.eng.Jobs.Start(s.eng.Context(), "health check", func(ctx context.Context, report func(string)) error {
		return s.eng.HealthCheck(ctx, true, report)
	})
	back(w, r, "/health")
}

// healthTidyVersions removes the earlier copies of Plex titles that hold
// nothing different.
func (s *Server) healthTidyVersions(w http.ResponseWriter, r *http.Request) {
	if !s.eng.StartTidyVersions() {
		s.flash(w, r, "/health", "Already running. Jobs shows how far it is.")
		return
	}
	s.flash(w, r, "/health", "Removing duplicate copies. Jobs shows how far it is, and how many went.")
}

func (s *Server) healthCompressBackups(w http.ResponseWriter, r *http.Request) {
	if !s.eng.StartRecompress() {
		s.flash(w, r, "/health", "Nothing to compress, or it's already running.")
		return
	}
	s.flash(w, r, "/health", "Compressing older backups. Each one is checked before it replaces the original.")
}

func (s *Server) healthVerifyBackups(w http.ResponseWriter, r *http.Request) {
	s.eng.Jobs.Start(s.eng.Context(), "test backups", s.eng.VerifyBackups)
	back(w, r, "/health")
}

// healthStandard turns standard backups on (with the recovery key) or off.
func (s *Server) healthStandard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.FormValue("off") == "1" {
		if err := s.st.DisableStandardBackups(ctx); err != nil {
			s.fail(w, err)
			return
		}
		s.flash(w, r, "/health", "Standard backups are off. New backups use the older .btbak format.")
		return
	}
	key := strings.TrimSpace(r.FormValue("recovery"))
	if key == "" {
		s.flash(w, r, "/health", "Type your recovery key first.")
		return
	}
	if err := s.st.EnableStandardBackups(ctx, key); err != nil {
		s.flash(w, r, "/health", "Not turned on: "+err.Error()+".")
		return
	}
	s.flash(w, r, "/health", "Standard backups are on. Press Back up now to make the first one.")
}

// healthBackupParts saves what new backups hold: everything, or the parts ticked.
func (s *Server) healthBackupParts(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, err)
		return
	}
	var parts []string
	if r.FormValue("what") == "some" {
		parts = store.CleanParts(r.Form["part"])
		if len(parts) == 0 && len(r.Form["part"]) == 0 {
			s.flash(w, r, "/health", "Tick at least one part, or choose Everything.")
			return
		}
	}
	if err := s.st.SetBackupPartsChoice(r.Context(), parts); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/health", "New backups will hold: "+store.PartsText(parts)+".")
}

// healthRestoreParts puts back the parts one backup holds, leaving the rest alone.
func (s *Server) healthRestoreParts(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.FormValue("name"))
	var found *store.BackupFile
	for _, b := range s.st.Backups(r.Context()) {
		if b.Name == name {
			found = &b
			break
		}
	}
	if found == nil {
		s.flash(w, r, "/health", "That backup is no longer kept.")
		return
	}
	path, what := found.Path, found.PartsText()
	s.eng.Jobs.Start(s.eng.Context(), "restore "+what+" ← "+name, func(ctx context.Context, report func(string)) error {
		res, err := s.st.RestoreParts(ctx, path, report)
		if err == nil {
			report(fmt.Sprintf("put back %s: %d rows. Everything else was left as it was.", store.PartsText(res.Parts), res.Rows))
		}
		return err
	})
	s.flash(w, r, "/health", "Putting back "+what+" from "+name+". Everything else stays as it is.")
}
