package web

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func (s *Server) routesExtra(admin *routeMux) {
	admin.HandleFunc("GET /library", s.libraryPage)
	admin.HandleFunc("POST /library/archive", s.archiveNow)
	admin.HandleFunc("POST /library/refresh", s.refreshLibraries)
	admin.HandleFunc("POST /library/arr", s.archiveArrNow)
	admin.HandleFunc("GET /library/lists/{id}", s.listPage)
	admin.HandleFunc("GET /library/lists/{id}/m3u", s.listM3U)
	admin.HandleFunc("POST /library/lists/{id}/copy", s.copyList)
	admin.HandleFunc("POST /library/lists/{id}/copy-ms", s.copyListMS)
	admin.HandleFunc("GET /library/restore", s.restorePage)
	admin.HandleFunc("POST /library/restore/playlists", s.restorePlaylists)
	admin.HandleFunc("GET /library/playlists/backup", s.playlistBackup)
	admin.HandleFunc("POST /library/restore/playlists-file", s.restorePlaylistFile)
	admin.HandleFunc("POST /library/restore/from-backup", s.restoreFromBackup)
	admin.HandleFunc("POST /library/restore/fields", s.restoreFields)
	admin.HandleFunc("GET /api/library/export", s.apiLibraryExport)
	admin.HandleFunc("GET /comics", s.comicsPage)
	admin.HandleFunc("POST /comics/import", s.comicsImport)
	admin.HandleFunc("GET /api/comics/export", s.apiComicsExport)
	s.routesRecs(admin)
}

func (s *Server) flash(w http.ResponseWriter, r *http.Request, to, msg string) {
	msg = core.Tidy(msg)
	// The apps: the message, with no page to go back to. They ask for JSON on
	// any of the website's buttons, or use the same route under /api.
	if strings.HasPrefix(r.URL.Path, "/api/") || wantsJSON(r) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, M{"ok": true, "message": msg})
		return
	}
	// Encoded, so quotes and accented titles survive the cookie.
	if len(msg) > 900 {
		msg = core.Cut(msg, 900) + "…"
	}
	http.SetCookie(w, &http.Cookie{Name: "flash", Value: "e:" + url.QueryEscape(msg), Path: "/", MaxAge: 30, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	back(w, r, to)
}

func takeFlash(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie("flash")
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: "flash", Path: "/", MaxAge: -1})
	if v, ok := strings.CutPrefix(c.Value, "e:"); ok {
		if msg, err := url.QueryUnescape(v); err == nil {
			return msg
		}
	}
	return c.Value
}

// ---------- library archive ----------

func (s *Server) libraryPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tm := newSteps()
	sum, err := s.st.ArchiveSummary(ctx)
	tm.mark("summary")
	if err != nil {
		s.fail(w, err)
		return
	}
	lists, err := s.st.Lists(ctx, "", "", "")
	tm.mark("lists")
	if err != nil {
		s.fail(w, err)
		return
	}
	if p := permsOf(r); len(p.hiddenLibList()) > 0 {
		lists = slices.DeleteFunc(lists, func(l *store.PlexList) bool { return p.libHidden(l.SectionID) })
		if sum != nil {
			sum.Sections = slices.DeleteFunc(sum.Sections, func(sec *store.ArchiveSection) bool { return p.libHidden(sec.SectionID) })
		}
	}
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	iq := store.ItemQuery{Search: strings.TrimSpace(q.Get("q")), Type: q.Get("type"), Offset: offset, Limit: 50, Hidden: permsOf(r).hiddenLibList()}
	var items []*store.PlexItem
	if iq.Search != "" || iq.Type != "" {
		if items, err = s.st.Items(ctx, iq); err != nil {
			s.fail(w, err)
			return
		}
	}
	tm.mark("items")
	last, _ := s.st.GetKV(ctx, "plex_archive_at")
	lastFull, _ := s.st.GetKV(ctx, "plex_archive_full_at")
	machine := ""
	if s.eng.HasPlex() {
		machine, _ = s.eng.MachineID(ctx)
	}
	tm.mark("plex")
	tm.header(w)
	var plexLibs []plex.Section
	if s.eng.HasPlex() {
		plexLibs, _ = s.eng.PlexLibraries(ctx)
	}
	s.render(w, "library", M{"PlexLibs": plexLibs, "Title": "Library", "Nav": "library", "Sum": sum, "Lists": lists, "Items": items, "IQ": iq,
		"Next": offset + 50, "HasMore": len(items) == 50, "LastRun": atoi64(last), "LastFull": atoi64(lastFull),
		"HasPlex": s.eng.HasPlex(), "Machine": machine, "Arr": s.eng.ArrInstances(), "Cfg": s.cfg,
		"Jobs": s.eng.Jobs.List(), "Refresh": s.eng.Jobs.AnyRunning(), "Flash": takeFlash(w, r)})
}

func atoi64(v string) int64 { n, _ := strconv.ParseInt(v, 10, 64); return n }

func (s *Server) archiveNow(w http.ResponseWriter, r *http.Request) {
	if !s.eng.HasPlex() {
		s.flash(w, r, "/library", "Set PLEX_URL and PLEX_TOKEN first.")
		return
	}
	full := r.FormValue("full") == "1"
	s.eng.Jobs.Start(s.eng.Context(), "archive ← plex", func(ctx context.Context, report func(string)) error {
		return s.eng.ArchivePlex(ctx, full, report)
	})
	back(w, r, "/library")
}

// refreshLibraries acts on the libraries ticked on the Library page: read
// them again here, or have Plex scan their folders.
func (s *Server) refreshLibraries(w http.ResponseWriter, r *http.Request) {
	if !s.eng.HasPlex() {
		s.flash(w, r, "/library", "Connect Plex first.")
		return
	}
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/library", "Could not read the form.")
		return
	}
	keys := r.PostForm["lib"]
	if len(keys) == 0 {
		s.flash(w, r, "/library", "Tick at least one library first.")
		return
	}
	if r.PostForm.Get("do") == "scan" {
		asked, err := s.eng.ScanLibraries(r.Context(), keys)
		if err != nil {
			s.flash(w, r, "/library", "Plex wasn't asked to scan everything: "+err.Error()+".")
			return
		}
		s.flash(w, r, "/library", "Plex is scanning "+strings.Join(asked, ", ")+". It works in the background; read the libraries again here once it has finished.")
		return
	}
	s.eng.Jobs.Start(s.eng.Context(), "re-read plex libraries", func(ctx context.Context, report func(string)) error {
		return s.eng.RereadLibraries(ctx, keys, report)
	})
	s.flash(w, r, "/library", "Reading "+strconv.Itoa(len(keys))+plural(len(keys), " library", " libraries")+" again. Progress is on Jobs.")
}

func (s *Server) archiveArrNow(w http.ResponseWriter, r *http.Request) {
	s.eng.Jobs.Start(s.eng.Context(), "archive ← sonarr/radarr", s.eng.ArchiveArr)
	back(w, r, "/library")
}

// versionsShown is how many earlier versions a list's page shows at first.
const versionsShown = 20

func (s *Server) listPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	l, err := s.st.GetList(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if l == nil || permsOf(r).libHidden(l.SectionID) {
		http.NotFound(w, r)
		return
	}
	// The newest few, unless all are asked for or an older one is open.
	total, _ := s.st.ItemVersionCount(ctx, l.Kind, l.ID)
	limit := versionsShown
	if r.URL.Query().Get("all") == "1" {
		limit = -1
	}
	versions, _ := s.eng.LatestListVersions(ctx, l, limit)
	// ?v= shows an earlier version's items in place of the latest.
	var showing *core.ListVersion
	if v, _ := strconv.ParseInt(r.URL.Query().Get("v"), 10, 64); v > 0 {
		for i := range versions {
			if versions[i].At == v {
				showing = &versions[i]
			}
		}
		if showing == nil && limit > 0 && total > len(versions) {
			limit = -1
			versions, _ = s.eng.LatestListVersions(ctx, l, limit)
			for i := range versions {
				if versions[i].At == v {
					showing = &versions[i]
				}
			}
		}
	}
	items := l.Items
	if showing != nil {
		items = showing.Items
	}
	var plexUsers []string
	if s.eng.HasPlex() {
		if us, err := s.eng.PlexUsers(ctx); err == nil {
			for _, u := range us {
				plexUsers = append(plexUsers, u.Name)
			}
		}
	}
	type msRow struct {
		Name, Kind string
		Users      []string
		Err        string
	}
	var ms []msRow
	for _, m := range s.eng.MediaServers() {
		us, err := s.eng.MediaServerUsers(ctx, m.Name)
		row := msRow{Name: m.Name, Kind: m.Kind, Users: us}
		if err != nil {
			row.Err = err.Error()
		}
		ms = append(ms, row)
	}
	s.render(w, "list", M{"Title": l.Title, "Nav": "library", "L": l, "Versions": total, "MoreVersions": limit > 0 && total > len(versions), "VersionList": versions, "Showing": showing, "Items": items, "PlexUsers": plexUsers,
		"MediaServers": ms, "Writes": s.cfg.PlexAllowWrites, "Jobs": s.eng.Jobs.List(), "Refresh": s.eng.Jobs.AnyRunning(),
		"Flash": takeFlash(w, r)})
}

func (s *Server) listM3U(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	l, err := s.st.GetList(r.Context(), id)
	if err != nil || l == nil || permsOf(r).libHidden(l.SectionID) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.m3u8"`, safeName(l.Title)))
	fmt.Fprintln(w, "#EXTM3U")
	fmt.Fprintf(w, "#PLAYLIST:%s\n", l.Title)
	for _, it := range l.Items {
		if it.File == "" {
			continue
		}
		fmt.Fprintf(w, "#EXTINF:-1,%s\n%s\n", it.Title, it.File)
	}
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
}

func (s *Server) copyList(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	req := core.CopyRequest{ListID: id, ToUser: r.FormValue("user"), Title: r.FormValue("title"), AsStatic: r.FormValue("static") == "1"}
	req.Version, _ = strconv.ParseInt(r.FormValue("version"), 10, 64)
	s.eng.Jobs.Start(s.eng.Context(), "copy playlist → "+personName(req.ToUser), func(ctx context.Context, report func(string)) error {
		return s.eng.CopyList(ctx, req, report)
	})
	back(w, r, "/library/lists/"+r.PathValue("id"))
}

func (s *Server) copyListMS(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	server, user, title := r.FormValue("server"), r.FormValue("user"), r.FormValue("title")
	s.eng.Jobs.Start(s.eng.Context(), "copy playlist → "+server, func(ctx context.Context, report func(string)) error {
		return s.eng.CopyToMediaServer(ctx, id, server, user, title, report)
	})
	back(w, r, "/library/lists/"+r.PathValue("id"))
}

func (s *Server) restorePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sum, err := s.st.ArchiveSummary(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	machine := ""
	if s.eng.HasPlex() {
		machine, _ = s.eng.MachineID(ctx)
	}
	from := r.URL.Query().Get("from")
	var plan []core.FieldChange
	var planErr string
	if from != "" && machine != "" {
		plan, err = s.eng.PlanFieldRestore(ctx, from)
		if err != nil {
			planErr = err.Error()
		}
	}
	shown := plan
	if len(shown) > 200 {
		shown = shown[:200]
	}
	// The playlists backups kept here, newest first, and the chosen one's playlists by owner.
	files := s.eng.PlaylistFiles()
	pb := r.URL.Query().Get("pb")
	if pb == "" && len(files) > 0 {
		pb = files[0].Name
	}
	var owners []playlistOwner
	var pbErr, pbMade string
	if pb != "" {
		if b, err := s.eng.PlaylistFileList(pb); err != nil {
			pbErr = err.Error()
		} else {
			owners = groupByOwner(b)
			pbMade = b.Created
		}
	}
	s.render(w, "restore", M{"Title": "Restore", "Nav": "library", "Servers": sum.Servers, "Machine": machine, "From": from,
		"Plan": shown, "PlanCount": len(plan), "PlanErr": planErr, "Writes": s.cfg.PlexAllowWrites,
		"Files": files, "PB": pb, "Owners": owners, "PBErr": pbErr, "PBMade": pbMade,
		"Jobs": s.eng.Jobs.List(), "Refresh": s.eng.Jobs.AnyRunning(), "Flash": takeFlash(w, r)})
}

func (s *Server) restorePlaylists(w http.ResponseWriter, r *http.Request) {
	from := r.FormValue("from")
	s.eng.Jobs.Start(s.eng.Context(), "restore playlists → plex", func(ctx context.Context, report func(string)) error {
		return s.eng.RestorePlaylists(ctx, from, report)
	})
	back(w, r, "/library/restore?from="+from)
}

// playlistBackup downloads every user's playlists (smart ones with their
// filter), each with its items and earlier versions, as one file.
func (s *Server) playlistBackup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="backtrackarr-playlists-`+time.Now().Format("20060102")+`.json"`)
	if err := s.eng.WritePlaylistBackup(r.Context(), w); err != nil {
		s.log.Error("playlist backup", "err", err)
	}
}

// playlistOwner is one person's playlists in a playlists backup.
type playlistOwner struct {
	Owner     string
	Playlists []playlistRow
	Missing   int // ones that existed when the backup was made
}

type playlistRow struct {
	Index       int
	Title, Type string
	Smart       bool
	Items       int
	DeletedAt   int64
}

func groupByOwner(b *core.PlaylistBackup) []playlistOwner {
	var out []playlistOwner
	at := map[string]int{}
	for i, p := range b.Playlists {
		owner := p.Owner
		if owner == "" {
			continue // can't be put back for anyone
		}
		k := strings.ToLower(owner)
		n, ok := at[k]
		if !ok {
			n = len(out)
			at[k] = n
			out = append(out, playlistOwner{Owner: owner})
		}
		row := playlistRow{Index: i, Title: p.Title, Type: p.ListType, Smart: p.Smart, Items: p.ItemCount, DeletedAt: p.DeletedAt}
		out[n].Playlists = append(out[n].Playlists, row)
		if p.DeletedAt == 0 {
			out[n].Missing++
		}
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a].Owner) < strings.ToLower(out[b].Owner) })
	for _, o := range out {
		sort.SliceStable(o.Playlists, func(a, b int) bool {
			return strings.ToLower(o.Playlists[a].Title) < strings.ToLower(o.Playlists[b].Title)
		})
	}
	return out
}

// restorePlaylistFile keeps a loaded playlists backup file and shows its playlists.
func (s *Server) restorePlaylistFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 512<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		s.flash(w, r, "/library/restore", "Upload failed. Choose a playlists backup file under 512 MB.")
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, _, err := r.FormFile("file")
	if err != nil {
		s.flash(w, r, "/library/restore", "Choose a playlists backup file first.")
		return
	}
	defer f.Close()
	name, err := s.eng.SavePlaylistUpload(f)
	if err != nil {
		s.flash(w, r, "/library/restore", "Couldn't use that file: "+err.Error()+".")
		return
	}
	s.flash(w, r, "/library/restore?pb="+url.QueryEscape(name)+"#playlists", "File loaded. Pick what to put back below.")
}

// restoreFromBackup recreates one playlist, one person's missing playlists,
// or everyone's, from a playlists backup kept here. New playlists only.
func (s *Server) restoreFromBackup(w http.ResponseWriter, r *http.Request) {
	pb := r.FormValue("pb")
	to := "/library/restore?pb=" + url.QueryEscape(pb) + "#playlists"
	if !s.cfg.PlexAllowWrites {
		s.flash(w, r, to, "Nothing was restored: writing to Plex is off. Set PLEX_ALLOW_WRITES=true and restart, then try again.")
		return
	}
	b, err := s.eng.PlaylistFileList(pb)
	if err != nil {
		s.flash(w, r, to, "Couldn't open that backup: "+err.Error()+".")
		return
	}
	pick := core.PlaylistPick{Index: -1, Owner: r.FormValue("owner")}
	what := "all missing playlists"
	if pick.Owner != "" {
		what = "missing playlists for " + pick.Owner
	}
	if v := r.FormValue("i"); v != "" {
		i, err := strconv.Atoi(v)
		if err != nil || i < 0 || i >= len(b.Playlists) {
			s.flash(w, r, to, "That playlist isn't in this backup.")
			return
		}
		pick = core.PlaylistPick{Index: i}
		what = fmt.Sprintf("%q for %s", b.Playlists[i].Title, personName(b.Playlists[i].Owner))
	}
	s.eng.Jobs.Start(s.eng.Context(), "restore "+what+" → plex", func(ctx context.Context, report func(string)) error {
		b, err := s.eng.PlaylistFileFor(pb, pick)
		if err != nil {
			return err
		}
		t, err := s.eng.RestoreFromBackup(ctx, b, pick, report)
		if err == nil {
			report("done: " + t.String())
		}
		return err
	})
	s.flash(w, r, to, "Restoring "+what+". Existing playlists are never changed; ones already there are skipped. Progress is under Jobs.")
}

func (s *Server) restoreFields(w http.ResponseWriter, r *http.Request) {
	from := r.FormValue("from")
	s.eng.Jobs.Start(s.eng.Context(), "restore custom fields → plex", func(ctx context.Context, report func(string)) error {
		return s.eng.ApplyFieldRestore(ctx, from, report)
	})
	back(w, r, "/library/restore?from="+from)
}

// apiLibraryExport streams the whole archive (items with full metadata, then
// lists with their items) as NDJSON: a portable copy independent of BackTrackarr.
func (s *Server) apiLibraryExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="plex-archive-`+time.Now().Format("20060102")+`.ndjson"`)
	enc := json.NewEncoder(w)
	err := s.st.EachItem(ctx, "", true, func(it *store.PlexItem) error {
		return enc.Encode(M{"record": "item", "item": it, "metadata": json.RawMessage(nonEmpty(it.Data))})
	})
	if err != nil {
		s.log.Error("library export", "err", err)
		return
	}
	lists, err := s.st.Lists(ctx, "", "", "")
	if err != nil {
		return
	}
	for _, l := range lists {
		full, err := s.st.GetList(ctx, l.ID)
		if err != nil || full == nil {
			continue
		}
		enc.Encode(M{"record": full.Kind, "list": full, "metadata": json.RawMessage(nonEmpty(full.Data))})
	}
}

func nonEmpty(b []byte) []byte {
	if len(b) == 0 {
		return []byte("null")
	}
	return b
}

// ---------- comics ----------

func (s *Server) comicsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	cq := store.ComicQuery{Search: strings.TrimSpace(q.Get("q")), ReadOnly: q.Get("read") == "1", Offset: offset, Limit: 100, NoRaw: true}
	tm := newSteps()
	comics, err := s.st.Comics(ctx, cq)
	if err != nil {
		s.fail(w, err)
		return
	}
	tm.mark("list")
	st, err := s.st.ComicStats(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	tm.mark("totals")
	tm.header(w)
	s.render(w, "comics", M{"Title": "Comics", "Nav": "comics", "Comics": comics, "Stats": st, "Q": cq,
		"Next": offset + 100, "HasMore": len(comics) == 100, "Dir": s.cfg.ClzImportDir,
		"Jobs": s.eng.Jobs.List(), "Refresh": s.eng.Jobs.AnyRunning(), "Flash": takeFlash(w, r)})
}

func (s *Server) comicsImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	if err := r.ParseMultipartForm(1 << 20); err != nil { // the rest goes to a temp file
		s.flash(w, r, "/comics", "Upload failed. Choose CLZ files under 2 GB.")
		return
	}
	defer r.MultipartForm.RemoveAll()
	files, done, err := s.formFiles(r)
	if err != nil {
		s.flash(w, r, "/comics", "Upload failed: "+err.Error())
		return
	}
	defer done()
	// A big file outlives the browser request, so it runs as a job.
	if err := s.eng.StartFileImport("CLZ import ← "+uploadLabel(files), files, core.FileImport{Mode: "comics"}); err != nil {
		s.flash(w, r, "/comics", "Upload failed: "+err.Error())
		return
	}
	back(w, r, "/comics")
}

func (s *Server) apiComicsExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="comics-`+time.Now().Format("20060102")+`.ndjson"`)
	enc := json.NewEncoder(w)
	if err := s.st.EachComic(r.Context(), func(c store.Comic, reads []int64) error {
		return enc.Encode(M{"comic": c, "reads": reads})
	}); err != nil {
		s.log.Error("comics export", "err", err)
	}
}
