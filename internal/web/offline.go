package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Downloads to watch offline, kept here for Frontarr's apps. Frontarr sends
// what each device has (with the owner's key, naming the Plex person), and
// gets back what that device should delete and whether the person may still
// download. Who has downloaded what is shown in Frontarr, through the JSON
// here: a person sees their own; "See everyone's downloads" sees everyone's,
// except titles in Plex libraries hidden from them. Removing asks the device
// to delete the file the next time it checks in.

const (
	// frontarrViewerHeader names the Frontarr person looking at downloads.
	// It is read only on the owner's key, and is separate from the person
	// header so that people nobody here is linked to still see their own.
	frontarrViewerHeader = "X-Frontarr-Viewer"
	offlineRolesKey      = "roles|offline-added"
	offlineOwnerKey      = "offline|owner"    // Frontarr's owner's Plex name
	offlineStoppedPrefix = "offline|stopped|" // + lower-case Plex name: may not download
)

func (s *Server) routesOffline(admin *routeMux) {
	admin.HandleFunc("POST /api/offline/sync", s.apiOfflineSync)
	admin.HandleFunc("GET /api/offline/allowed", s.apiOfflineAllowed)
	admin.HandleFunc("GET /api/offline", s.apiOfflineList)
	admin.HandleFunc("POST /api/offline/remove", s.apiOfflineRemove)
	admin.HandleFunc("POST /api/offline/keep", s.apiOfflineKeep)
	admin.HandleFunc("POST /api/offline/stop", s.apiOfflineStop)
	admin.HandleFunc("GET /downloads", s.downloadsPage)
	admin.HandleFunc("POST /downloads/remove", s.downloadsAct)
	admin.HandleFunc("POST /downloads/keep", s.downloadsAct)
}

// downloadsPage shows who has downloaded what, from the JSON above: the
// person's own, or everyone's with "See everyone's downloads".
func (s *Server) downloadsPage(w http.ResponseWriter, r *http.Request) {
	v := s.viewerOf(r)
	title := "My downloads"
	if v.everyone {
		title = "Who has downloaded what"
	}
	data := M{"Title": title, "Nav": "downloads", "Everyone": v.everyone}
	if wantsBlocks(r) { // the Mac app runs no scripts: the list comes with the page
		files, devs, err := s.offlineShown(r.Context(), v, false)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		data["Plain"], data["Devices"] = true, downloadsByDevice(files, devs)
	}
	s.render(w, "downloads", data)
}

// plainDevice is a device and what is on it, for the page without its script.
type plainDevice struct {
	store.OfflineDevice
	Person, Size string
	Bytes        int64
	Files        []plainDownload
}

type plainDownload struct {
	ID                 int64
	Title, State, Size string
	Removing           bool
}

// downloadsByDevice sorts downloads under the device they are on, the one
// using the most space first.
func downloadsByDevice(files []store.OfflineFile, devs map[string]store.OfflineDevice) []*plainDevice {
	by := map[string]*plainDevice{}
	var out []*plainDevice
	for _, f := range files {
		d := by[f.Device]
		if d == nil {
			d = &plainDevice{OfflineDevice: devs[f.Device], Person: personName(f.Plex)}
			d.ID, d.Name = f.Device, cmpOr(d.Name, "A device")
			by[f.Device] = d
			out = append(out, d)
		}
		p := plainDownload{ID: f.ID, Title: cmpOr(f.Title, "A title"), Removing: f.RemoveAt > 0, State: "Downloading"}
		if f.Size > 0 {
			p.Size = size(f.Size)
		}
		switch {
		case p.Removing:
			p.State = "Waiting for the device"
		case f.Status == store.OfflineDone:
			p.State = "Downloaded"
		case f.Status == store.OfflineFailed:
			p.State = "Failed"
		}
		d.Bytes += f.Size
		d.Files = append(d.Files, p)
	}
	for _, d := range out {
		if d.Bytes > 0 {
			d.Size = size(d.Bytes)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out
}

// downloadsAct is Remove and Keep pressed on the page without its script.
func (s *Server) downloadsAct(w http.ResponseWriter, r *http.Request) {
	ctx, v := r.Context(), s.viewerOf(r)
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	in := offlinePick{ID: id, Device: strings.TrimSpace(r.FormValue("device"))}
	if in.ID <= 0 && in.Device == "" {
		s.flash(w, r, "/downloads", "Say which downloads.")
		return
	}
	ids, err := s.offlineIDs(ctx, v, in)
	if err == nil && len(ids) == 0 {
		s.flash(w, r, "/downloads", "That download isn't there any more.")
		return
	}
	msg := "Kept: it won't be deleted."
	if err == nil && strings.HasSuffix(r.URL.Path, "/keep") {
		_, err = s.st.KeepOffline(ctx, ids)
	} else if err == nil {
		var n int
		n, err = s.st.AskOfflineRemove(ctx, ids, v.by)
		msg = offlineRemoveMessage(n)
	}
	if err != nil {
		msg = "Not changed: " + err.Error()
	}
	s.flash(w, r, "/downloads", msg)
}

// offlineViewer is who is looking, and so what they see.
type offlineViewer struct {
	everyone bool   // sees and removes everyone's downloads
	stop     bool   // may stop people downloading
	plex     string // their own Plex name: their own downloads
	by       string // the name a removal is asked by
	perms    permSet
}

func (v offlineViewer) sees(f store.OfflineFile) bool {
	if !v.everyone && !store.SamePlex(f.Plex, v.plex) {
		return false
	}
	return f.Section == "" || !v.perms.libHidden(f.Section)
}

func (s *Server) viewerOf(r *http.Request) offlineViewer {
	ctx := r.Context()
	p := permsOf(r)
	if who := strings.TrimSpace(r.Header.Get(frontarrViewerHeader)); who != "" && p.owner {
		owner, _ := s.st.GetKV(ctx, offlineOwnerKey)
		if who == "owner" || store.SamePlex(who, owner) {
			return offlineViewer{everyone: true, stop: true, plex: owner, by: "the owner", perms: p}
		}
		if a := s.accountForPlex(ctx, who); a != "" {
			vp := s.permsFor(ctx, a)
			return offlineViewer{everyone: vp.can("downloads.everyone"), stop: vp.can("downloads.everyone") && vp.can("people"),
				plex: who, by: vp.shown, perms: vp}
		}
		// A Plex person nobody here is linked to: their own, nothing else.
		return offlineViewer{plex: who, by: who, perms: permSet{user: who, has: map[string]bool{}}}
	}
	return offlineViewer{everyone: p.can("downloads.everyone"), stop: p.can("downloads.everyone") && p.can("people"),
		plex: p.plexUser, by: p.shown, perms: p}
}

// offlineAllowed says whether a Plex person may download.
func (s *Server) offlineAllowed(ctx context.Context, plex string) bool {
	if owner, _ := s.st.GetKV(ctx, offlineOwnerKey); store.SamePlex(plex, owner) {
		return true
	}
	if a := s.accountForPlex(ctx, plex); a != "" {
		return s.permsFor(ctx, a).can("offline")
	}
	v, _ := s.st.GetKV(ctx, offlineStoppedPrefix+strings.ToLower(strings.TrimSpace(plex)))
	return v == ""
}

const offlineStopMessage = "Downloads are turned off for you. Ask the owner to turn them back on."

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(v) != nil {
		jsonError(w, http.StatusBadRequest, "That isn't something this understands.")
		return false
	}
	return true
}

// apiOfflineSync is one device saying what it has. Frontarr fills in the
// person, and the Plex library of each title.
func (s *Server) apiOfflineSync(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Person string `json:"person"`
		Owner  bool   `json:"owner"`
		Device struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			App  string `json:"app"`
		} `json:"device"`
		Full  bool `json:"full"`
		Items []struct {
			Key       string `json:"key"`
			Title     string `json:"title"`
			Section   string `json:"section"`
			Size      int64  `json:"size"`
			Converted bool   `json:"converted"`
			Status    string `json:"status"`
			Started   int64  `json:"started"`
		} `json:"items"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Person = strings.TrimSpace(in.Person)
	in.Device.ID = strings.TrimSpace(in.Device.ID)
	if in.Person == "" || in.Device.ID == "" || len(in.Device.ID) > 100 || len(in.Items) > 5000 {
		jsonError(w, http.StatusBadRequest, "Say who and which device.")
		return
	}
	if in.Owner {
		_ = s.st.SetKV(ctx, offlineOwnerKey, in.Person)
	}
	files := make([]store.OfflineFile, 0, len(in.Items))
	for _, it := range in.Items {
		if it.Key == "" || len(it.Key) > 200 || !store.OfflineStatusKnown(it.Status) {
			jsonError(w, http.StatusBadRequest, "A download in the list isn't valid.")
			return
		}
		files = append(files, store.OfflineFile{Key: it.Key, Title: clip(it.Title, 300), Section: clip(it.Section, 40), Size: max(it.Size, 0),
			Converted: it.Converted, Status: it.Status, Started: it.Started})
	}
	dev := store.OfflineDevice{ID: in.Device.ID, Plex: in.Person, Name: clip(in.Device.Name, 100), App: clip(in.Device.App, 20)}
	remove, err := s.st.SyncOffline(ctx, dev, files, in.Full)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "Not saved: "+err.Error())
		return
	}
	out := M{"remove": remove, "allowed": s.offlineAllowed(ctx, in.Person)}
	if out["allowed"] == false {
		out["message"] = offlineStopMessage
	}
	writeJSON(w, out)
}

func clip(v string, n int) string {
	v = strings.TrimSpace(v)
	if len(v) > n {
		return v[:n]
	}
	return v
}

func (s *Server) apiOfflineAllowed(w http.ResponseWriter, r *http.Request) {
	who := strings.TrimSpace(r.URL.Query().Get("person"))
	if who == "" {
		jsonError(w, http.StatusBadRequest, "Who?")
		return
	}
	ok := s.offlineAllowed(r.Context(), who)
	out := M{"allowed": ok}
	if !ok {
		out["message"] = offlineStopMessage
	}
	writeJSON(w, out)
}

type offlineItem struct {
	ID        int64  `json:"id"`
	Person    string `json:"person"`
	Name      string `json:"name"`
	Device    string `json:"device"`
	DeviceNm  string `json:"device_name"`
	App       string `json:"app"`
	Key       string `json:"key"`
	Title     string `json:"title"`
	Size      int64  `json:"size"`
	Converted bool   `json:"converted"`
	Status    string `json:"status"`
	Started   int64  `json:"started"`
	Updated   int64  `json:"updated"`
	Removing  bool   `json:"removing"`
	RemoveBy  string `json:"remove_by,omitempty"`
	LastSeen  int64  `json:"last_seen"`
}

type offlineGroup struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Person   string `json:"person,omitempty"`
	App      string `json:"app,omitempty"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
	Removing int    `json:"removing"`
	Devices  int    `json:"devices,omitempty"`
	LastSeen int64  `json:"last_seen,omitempty"`
	Allowed  *bool  `json:"allowed,omitempty"`
	Owner    bool   `json:"owner,omitempty"`
	Linked   bool   `json:"linked,omitempty"`
}

// offlineShown is what the viewer may see, newest first.
func (s *Server) offlineShown(ctx context.Context, v offlineViewer, withRemoved bool) ([]store.OfflineFile, map[string]store.OfflineDevice, error) {
	all, err := s.st.OfflineFiles(ctx, withRemoved)
	if err != nil {
		return nil, nil, err
	}
	devs, err := s.st.OfflineDevices(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := all[:0]
	for _, f := range all {
		if v.sees(f) {
			out = append(out, f)
		}
	}
	return out, devs, nil
}

// apiOfflineList is who has downloaded what. Filters: person, device,
// status (downloading, done, failed, removing, removed), q (title search),
// removed=1 to list removed ones too.
func (s *Server) apiOfflineList(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	v := s.viewerOf(r)
	status := q.Get("status")
	files, devs, err := s.offlineShown(ctx, v, q.Get("removed") == "1" || status == "removed")
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	owner, _ := s.st.GetKV(ctx, offlineOwnerKey)
	names := map[string]string{} // lower Plex name -> how to show it
	linked := map[string]bool{}
	if as, err := s.st.Accounts(ctx); err == nil {
		for _, a := range as {
			if a.PlexUser != "" {
				names[strings.ToLower(a.PlexUser)] = a.Shown()
				linked[strings.ToLower(a.PlexUser)] = true
			}
		}
	}
	nameOf := func(plex string) string {
		if n := names[strings.ToLower(plex)]; n != "" {
			return n
		}
		return plex
	}
	words := strings.Fields(strings.ToLower(q.Get("q")))
	people, devices := map[string]*offlineGroup{}, map[string]*offlineGroup{}
	items := []offlineItem{}
	var total offlineGroup
	for _, f := range files {
		d := devs[f.Device]
		pk := strings.ToLower(f.Plex)
		// People and devices are counted over everything, so the totals
		// don't change while searching.
		if f.Status != store.OfflineRemoved {
			pg := people[pk]
			if pg == nil {
				pg = &offlineGroup{ID: f.Plex, Name: nameOf(f.Plex), Owner: store.SamePlex(f.Plex, owner), Linked: linked[pk]}
				people[pk] = pg
			}
			dg := devices[f.Device]
			if dg == nil {
				dg = &offlineGroup{ID: f.Device, Name: cmpOr(d.Name, "A device"), Person: nameOf(f.Plex), App: d.App, LastSeen: d.LastSeen}
				devices[f.Device] = dg
			}
			for _, g := range []*offlineGroup{pg, dg, &total} {
				g.Files++
				g.Bytes += f.Size
				if f.RemoveAt > 0 {
					g.Removing++
				}
			}
		}
		if p := q.Get("person"); p != "" && !store.SamePlex(p, f.Plex) {
			continue
		}
		if dv := q.Get("device"); dv != "" && dv != f.Device {
			continue
		}
		removing := f.RemoveAt > 0 && f.Status != store.OfflineRemoved
		if status != "" && !(status == f.Status && !removing || status == "removing" && removing) {
			continue
		}
		if len(words) > 0 {
			hay := strings.ToLower(f.Title + " " + nameOf(f.Plex) + " " + d.Name)
			if !allIn(hay, words) {
				continue
			}
		}
		if len(items) < 2000 {
			items = append(items, offlineItem{ID: f.ID, Person: f.Plex, Name: nameOf(f.Plex), Device: f.Device, DeviceNm: cmpOr(d.Name, "A device"), App: d.App,
				Key: f.Key, Title: f.Title, Size: f.Size, Converted: f.Converted, Status: f.Status, Started: f.Started, Updated: f.Updated,
				Removing: removing, RemoveBy: f.RemoveBy, LastSeen: d.LastSeen})
		}
	}
	devCount := map[string]int{}
	for _, d := range devices {
		for _, f := range files {
			if f.Device == d.ID {
				devCount[strings.ToLower(f.Plex)]++
				break
			}
		}
	}
	pl := make([]offlineGroup, 0, len(people))
	for k, g := range people {
		g.Devices = devCount[k]
		if v.everyone {
			ok := s.offlineAllowed(ctx, g.ID)
			g.Allowed = &ok
		}
		pl = append(pl, *g)
	}
	sort.Slice(pl, func(i, j int) bool {
		return pl[i].Bytes > pl[j].Bytes || pl[i].Bytes == pl[j].Bytes && pl[i].Name < pl[j].Name
	})
	dl := make([]offlineGroup, 0, len(devices))
	for _, g := range devices {
		dl = append(dl, *g)
	}
	sort.Slice(dl, func(i, j int) bool {
		return dl[i].Bytes > dl[j].Bytes || dl[i].Bytes == dl[j].Bytes && dl[i].Name < dl[j].Name
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"everyone": v.everyone, "can_stop": v.stop, "people": pl, "devices": dl, "items": items,
		"total": M{"files": total.Files, "bytes": total.Bytes, "removing": total.Removing, "people": len(pl), "devices": len(dl)},
		"now":   time.Now().Unix()})
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func allIn(hay string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// offlinePick is which downloads a remove (or keep) is about: one, a
// person's, a device's, or everything the viewer can see.
type offlinePick struct {
	ID     int64  `json:"id"`
	Person string `json:"person"`
	Device string `json:"device"`
	All    bool   `json:"all"`
}

// offlineIDs are the downloads picked, of those the viewer may see.
func (s *Server) offlineIDs(ctx context.Context, v offlineViewer, in offlinePick) ([]int64, error) {
	files, _, err := s.offlineShown(ctx, v, false)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, f := range files {
		switch {
		case in.ID > 0 && f.ID != in.ID:
		case in.Person != "" && !store.SamePlex(in.Person, f.Plex):
		case in.Device != "" && in.Device != f.Device:
		default:
			ids = append(ids, f.ID)
		}
	}
	return ids, nil
}

func (s *Server) offlinePicked(w http.ResponseWriter, r *http.Request) (offlineViewer, []int64, bool) {
	ctx := r.Context()
	var in offlinePick
	if !readJSON(w, r, &in) {
		return offlineViewer{}, nil, false
	}
	if in.ID <= 0 && in.Person == "" && in.Device == "" && !in.All {
		jsonError(w, http.StatusBadRequest, "Say which downloads.")
		return offlineViewer{}, nil, false
	}
	v := s.viewerOf(r)
	ids, err := s.offlineIDs(ctx, v, in)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return v, nil, false
	}
	if in.ID > 0 && len(ids) == 0 {
		jsonError(w, http.StatusNotFound, "That download isn't there any more.")
		return v, nil, false
	}
	return v, ids, true
}

func (s *Server) apiOfflineRemove(w http.ResponseWriter, r *http.Request) {
	v, ids, ok := s.offlinePicked(w, r)
	if !ok {
		return
	}
	n, err := s.st.AskOfflineRemove(r.Context(), ids, v.by)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "Not asked: "+err.Error())
		return
	}
	writeJSON(w, M{"ok": true, "count": n, "message": offlineRemoveMessage(n)})
}

func offlineRemoveMessage(n int) string {
	switch {
	case n == 1:
		return "It will be deleted the next time that device checks in."
	case n > 1:
		return strconv.Itoa(n) + " downloads will be deleted the next time each device checks in."
	}
	return "Nothing to remove."
}

func (s *Server) apiOfflineKeep(w http.ResponseWriter, r *http.Request) {
	_, ids, ok := s.offlinePicked(w, r)
	if !ok {
		return
	}
	n, err := s.st.KeepOffline(r.Context(), ids)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, M{"ok": true, "count": n, "message": "Kept: it won't be deleted."})
}

// apiOfflineStop stops a person downloading, or lets them again. For someone
// with a sign-in here it takes away (or gives back) their "Download to watch
// offline" permission, so it shows on the People page too.
func (s *Server) apiOfflineStop(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Person string `json:"person"`
		Stop   bool   `json:"stop"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Person = strings.TrimSpace(in.Person)
	v := s.viewerOf(r)
	if !v.stop {
		jsonError(w, http.StatusForbidden, "You can't change who may download.")
		return
	}
	if in.Person == "" {
		jsonError(w, http.StatusBadRequest, "Who?")
		return
	}
	if owner, _ := s.st.GetKV(ctx, offlineOwnerKey); store.SamePlex(in.Person, owner) {
		jsonError(w, http.StatusBadRequest, "The owner can always download.")
		return
	}
	if name := s.accountForPlex(ctx, in.Person); name != "" {
		a, err := s.st.GetAccount(ctx, name)
		if err != nil || a == nil {
			jsonError(w, http.StatusNotFound, "That person isn't here any more.")
			return
		}
		if a.Role == roleAdmin {
			jsonError(w, http.StatusBadRequest, a.Shown()+" is an admin, and admins can always download. Change their role on the People page first.")
			return
		}
		a.Grants = without(a.Grants, "offline")
		a.Denies = without(a.Denies, "offline")
		if in.Stop {
			a.Denies = append(a.Denies, "offline")
		} else if !s.roleHas(ctx, a.Role, "offline") {
			a.Grants = append(a.Grants, "offline")
		}
		if err := s.st.UpdateAccount(ctx, *a); err != nil {
			jsonError(w, http.StatusInternalServerError, "Not changed: "+err.Error())
			return
		}
		s.forgetPerms()
	} else {
		val := ""
		if in.Stop {
			val = "1"
		}
		if err := s.st.SetKV(ctx, offlineStoppedPrefix+strings.ToLower(in.Person), val); err != nil {
			jsonError(w, http.StatusInternalServerError, "Not changed: "+err.Error())
			return
		}
	}
	msg := in.Person + " can download again."
	if in.Stop {
		msg = in.Person + " can't download any more. What they have stays until you remove it."
	}
	writeJSON(w, M{"ok": true, "allowed": !in.Stop, "message": msg})
}

func (s *Server) roleHas(ctx context.Context, role, perm string) bool {
	roles, err := s.roles(ctx)
	if err != nil {
		return false
	}
	for _, r := range roles {
		if r.ID == role {
			return slices.Contains(r.Perms, perm)
		}
	}
	return false
}
