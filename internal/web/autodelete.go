package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func (s *Server) routesAutoDelete(admin *routeMux) {
	s.routesPeople(admin)
	s.routesNotify(admin)
	admin.HandleFunc("GET /autodelete", s.autoDeletePage)
	admin.HandleFunc("POST /autodelete/rule", s.autoDeleteRule)
	admin.HandleFunc("POST /autodelete/title", s.autoDeleteTitle)
	admin.HandleFunc("POST /autodelete/rules", s.autoDeleteRules)
	admin.HandleFunc("GET /autodelete/suggest", s.autoDeleteSuggest)
	admin.HandleFunc("POST /autodelete/settings", s.autoDeleteSettings)
	admin.HandleFunc("POST /autodelete/run", s.autoDeleteRun)
	admin.HandleFunc("POST /autodelete/now", s.autoDeleteNow)
	admin.HandleFunc("POST /autodelete/keep", s.autoDeleteKeep)
	admin.HandleFunc("POST /autodelete/dvr", s.autoDeleteDVR)
	admin.HandleFunc("POST /autodelete/dvr-dupes", s.autoDeleteDVRDupes)
	admin.HandleFunc("POST /autodelete/dvr-dupes/clean", s.autoDeleteDVRDupesClean)
	admin.HandleFunc("GET /api/now-playing", s.apiNowPlaying)
	admin.HandleFunc("POST /api/now-playing/end", s.apiEndSession)
	admin.HandleFunc("POST /import/source/{name}", s.importSource)
}

func (s *Server) apiNowPlaying(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.NowPlaying(r.Context())
	rows = s.libFilterOf(r).nowPlaying(rows)
	if err != nil {
		s.fail(w, err)
		return
	}
	setDisplayNames(s.eng.DisplayNames(r.Context()))
	for i := range rows {
		rows[i].User = personName(rows[i].User) // this list is only shown, never sent back
		rows[i].FinishAt = s.eng.FinishPercent(rows[i].Media.Kind)
		rows[i].CanStop = s.eng.CanStopPlayback(rows[i].Source)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"items": rows, "frontarr": s.frontarrAddr() != "" && permsOf(r).can("frontarr")})
}

// apiEndSession stops a Plex stream and removes it from Now Playing. Sources
// BackTrackarr can't control are only removed from the list.
func (s *Server) apiEndSession(w http.ResponseWriter, r *http.Request) {
	res, err := s.eng.EndPlayback(r.Context(), r.FormValue("key"), r.FormValue("message"))
	var shown core.EndPlaybackError
	if errors.As(err, &shown) {
		jsonError(w, http.StatusBadGateway, shown.Error())
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if !res.Found {
		jsonError(w, http.StatusNotFound, "That session has already ended.")
		return
	}
	writeJSON(w, M{"ok": true, "stopped": res.Stopped})
}

func (s *Server) importSource(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.eng.StartSourceImport(name); err != nil {
		s.flash(w, r, "/import", "Couldn't start the import: "+err.Error())
		return
	}
	done(w, r, "/import", "Importing from "+name+". It runs in the background.")
}

// knownUsers is everyone who can be chosen for a rule: the people shown in
// the app, including those with Plex access who haven't watched anything yet.
func (s *Server) knownUsers(ctx context.Context) []string {
	out := s.eng.PickablePeople(ctx)
	setDisplayNames(s.eng.DisplayNames(ctx))
	// In the order they read on screen, which is by the name shown.
	sort.SliceStable(out, func(a, b int) bool {
		return strings.ToLower(personName(out[a])) < strings.ToLower(personName(out[b]))
	})
	return out
}

type pickRow struct {
	Name    string
	Checked bool
}

func picks(all, chosen []string) []pickRow {
	on := map[string]bool{}
	for _, c := range chosen {
		on[strings.ToLower(c)] = true
	}
	out := make([]pickRow, 0, len(all))
	for _, n := range all {
		out = append(out, pickRow{n, on[strings.ToLower(n)]})
	}
	return out
}

// deleteTitleRow is one show or movie in the catalog with its own rule.
type deleteTitleRow struct {
	Instance, Kind, Title string
	ArrID                 int64
	Year, GraceMinutes    int
	KeepLast              int // a show's newest episodes that always stay
	Enabled               bool
	Whole                 bool   // remove the whole show once every episode is watched
	People                string // comma-separated, as the form carries it
	Was                   string // the rule as loaded, to save only what changed
}

func ruleSig(on, whole bool, people []string, grace, keep int) string {
	clean := make([]string, 0, len(people))
	for _, p := range people {
		if p = strings.TrimSpace(p); p != "" {
			clean = append(clean, p)
		}
	}
	sort.Slice(clean, func(a, b int) bool { return strings.ToLower(clean[a]) < strings.ToLower(clean[b]) })
	sig := strconv.FormatBool(on) + "|" + strings.ToLower(strings.Join(clean, ",")) + "|" + strconv.Itoa(grace)
	if whole {
		sig += "|whole"
	}
	if keep > 0 {
		sig += "|keep" + strconv.Itoa(keep)
	}
	return sig
}

func splitPeople(v string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" && !seen[strings.ToLower(p)] {
			seen[strings.ToLower(p)] = true
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) autoDeletePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	f := catalogFilter(q)
	tm := newSteps()
	_ = s.eng.FoldSharedWait(ctx)
	tm.mark("options")
	titles, err := s.st.CatalogTitles(ctx, f)
	if err != nil {
		s.fail(w, err)
		return
	}
	tm.mark("titles")
	total := s.st.CatalogCount(ctx, f)
	tm.mark("count")
	users := s.knownUsers(ctx)
	tm.mark("people")
	opts := s.eng.AutoDeleteOptions(ctx)
	rows := make([]deleteTitleRow, 0, len(titles))
	for _, t := range titles {
		if !t.Enabled && !t.WholeSeries && len(t.Users) == 0 {
			t.GraceMinutes = opts.NewWaitMinutes() // no rule yet: it would start with the usual wait
		}
		rows = append(rows, deleteTitleRow{Instance: t.Instance, Kind: t.Kind, Title: t.Title, ArrID: t.ArrID, Year: t.Year, GraceMinutes: t.GraceMinutes,
			Enabled: t.Enabled, Whole: t.WholeSeries, People: strings.Join(t.Users, ", "), KeepLast: t.KeepLast, Was: ruleSig(t.Enabled, t.WholeSeries, t.Users, t.GraceMinutes, t.KeepLast)})
	}
	prev := &core.DeletePreview{}
	if q.Get("preview") == "1" {
		if prev, err = s.eng.PreviewDeletes(ctx); err != nil {
			s.fail(w, err)
			return
		}
	}
	ready, problems := prev.Ready, prev.Problems
	tm.mark("preview")
	dvr := s.eng.DVRRules(ctx)
	type dvrShow struct {
		Key, Title, Library string
		Checked             bool
	}
	var dvrShows []dvrShow
	dvrReady := s.eng.DVRShowsReady(ctx) // the first time takes seconds: the page doesn't wait
	for _, sh := range dvrShowsIf(ctx, s, dvrReady) {
		on := false
		for _, k := range dvr.Shows {
			on = on || k == sh.RatingKey
		}
		dvrShows = append(dvrShows, dvrShow{sh.RatingKey, sh.Title, sh.Section, on})
	}
	tm.mark("dvr")
	// Recordings Sonarr has copies of: worked out only when asked, since it
	// asks Sonarr and Plex about every recorded show.
	var dupes []core.DVRDupe
	var dupeProblems []string
	if q.Get("dupes") == "1" {
		dupes, dupeProblems = s.eng.DVRDupesPreview(ctx)
		tm.mark("dvr dupes")
	}
	scope := s.eng.AutoDeleteScope(ctx)
	servers := make([]string, 0, len(s.cfg.Arr))
	for _, a := range s.eng.ArrInstances() {
		servers = append(servers, a.Name)
	}
	libraries, _ := s.st.PlexLibraryNames(ctx)
	tm.mark("libraries")
	history := s.deleteHistory(ctx, q)
	tm.mark("log")
	page := func(offset int) string { return catalogURL(f, f.Sort, offset) }
	// A column heading sorts by that column; pressed again, name flips to Z to A.
	nameSort := "name-z"
	if f.Sort == "name-z" {
		nameSort = ""
	}
	// The person filter offers everyone known, and whoever it is set to now.
	filterPeople := users
	if f.Person != "" && !picksHas(users, f.Person) {
		filterPeople = append(append([]string{}, users...), f.Person)
	}
	state := ""
	if f.OnlyOn {
		state = "on"
	} else if f.OnlyOff {
		state = "off"
	}
	users2, _ := s.visibleUsers(ctx)
	tm.mark("users")
	tm.header(w)
	s.render(w, "autodelete", M{"Title": "Auto-delete", "Nav": "autodelete", "On": s.eng.AutoDeleteOn(ctx), "Rows": rows, "Filter": f,
		"HasUsers": len(users) > 0, "AllUsers": users, "MainUser": s.defaultUser(users2), "Previewed": q.Get("preview") == "1", "Ready": ready, "Problems": problems, "Scope": scope,
		"Servers": picks(servers, scope.Servers), "ServerNames": servers, "Libraries": picks(libraries, scope.Libraries), "History": history,
		"Skipped": prev.Skipped, "NoLibrary": prev.NoLibrary, "Waiting": prev.Waiting, "Newest": prev.Newest, "Kept": prev.Kept, "Opts": opts, "TagUsers": picks(users, opts.TagUsers),
		"DVR": dvr, "DVRLibraries": picks(libraries, dvr.Libraries), "DVRUsers": picks(users, dvr.Users), "DVRShows": dvrShows, "DVRLoading": !dvrReady, "HasPlex": s.eng.HasPlex(),
		"DupesOn": s.eng.DVRDupesOn(ctx), "DupesShown": q.Get("dupes") == "1", "Dupes": dupes, "DupesReady": readyDupes(dupes), "DupeProblems": dupeProblems,
		"Total": total, "From": f.Offset + 1, "To": f.Offset + len(rows), "Here": page(f.Offset),
		"HasMore": f.Offset+len(rows) < total, "NextURL": page(f.Offset + 100), "HasPrev": f.Offset > 0, "PrevURL": page(max(f.Offset-100, 0)),
		"NewWait": opts.NewWaitMinutes(), "State": state, "FilterPeople": picks(filterPeople, []string{f.Person}), "Filtered": f.Search != "" || f.Kind != "" || f.Instance != "" || state != "" || f.Person != "",
		"SortName": catalogURL(f, nameSort, 0), "SortSource": catalogURL(f, "source", 0), "SortTicked": catalogURL(f, "ticked", 0), "SortWait": catalogURL(f, "wait", 0),
		"Jobs": s.eng.Jobs.List(), "Refresh": s.eng.Jobs.AnyRunning(), "Flash": takeFlash(w, r)})
	tm.logIfSlow(s.log, "autodelete")
}

// deleteHistoryRows is how many deletions the history shows at a time.
const deleteHistoryRows = 10

type deleteHistory struct {
	Rows             []store.DeleteLogRow
	Search, Result   string
	Filtered         bool
	Total, From, To  int
	PrevURL, NextURL string
}

// deleteHistory reads one page of the Auto-Delete History section. Its
// address fields start with h, apart from the catalog's on the same page.
func (s *Server) deleteHistory(ctx context.Context, q url.Values) deleteHistory {
	f := store.DeleteLogFilter{Search: strings.TrimSpace(q.Get("hq"))}
	if v := q.Get("hresult"); v == "deleted" || v == "failed" {
		f.Result = v
	}
	h := deleteHistory{Search: f.Search, Result: f.Result, Filtered: f != store.DeleteLogFilter{}}
	var err error
	if h.Total, err = s.st.DeleteLogCount(ctx, f); err != nil {
		s.log.Warn("auto-delete history", "err", err)
	}
	offset, _ := strconv.Atoi(q.Get("hoffset"))
	offset = max(offset, 0)
	if offset >= h.Total {
		offset = 0
	}
	if h.Rows, err = s.st.DeleteLogPage(ctx, f, deleteHistoryRows, offset); err != nil {
		s.log.Warn("auto-delete history", "err", err)
	}
	h.From, h.To = offset+1, offset+len(h.Rows)
	link := func(offset int) string {
		v := url.Values{}
		for k, val := range map[string]string{"hq": f.Search, "hresult": f.Result} {
			if val != "" {
				v.Set(k, val)
			}
		}
		if offset > 0 {
			v.Set("hoffset", strconv.Itoa(offset))
		}
		return "/autodelete?" + v.Encode() + "#history"
	}
	if offset > 0 {
		h.PrevURL = link(max(offset-deleteHistoryRows, 0))
	}
	if h.To < h.Total {
		h.NextURL = link(h.To)
	}
	return h
}

func picksHas(all []string, name string) bool {
	for _, n := range all {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// catalogFilter reads the catalog's filters and order from the address.
func catalogFilter(q url.Values) store.TitleFilter {
	f := store.TitleFilter{Search: strings.TrimSpace(q.Get("q")), Instance: q.Get("instance"), Person: strings.TrimSpace(q.Get("person"))}
	if k := q.Get("kind"); k == "series" || k == "movie" {
		f.Kind = k
	}
	switch {
	case q.Get("state") == "on" || q.Get("on") == "1": // on=1: links saved before the state filter
		f.OnlyOn = true
	case q.Get("state") == "off":
		f.OnlyOff = true
	}
	if _, ok := store.TitleSorts[q.Get("sort")]; ok {
		f.Sort = q.Get("sort")
	}
	f.Offset, _ = strconv.Atoi(q.Get("offset"))
	if f.Offset < 0 {
		f.Offset = 0
	}
	return f
}

// catalogURL is the address of a catalog page with these filters.
func catalogURL(f store.TitleFilter, sortBy string, offset int) string {
	v := url.Values{}
	if f.Search != "" {
		v.Set("q", f.Search)
	}
	if f.OnlyOn {
		v.Set("state", "on")
	} else if f.OnlyOff {
		v.Set("state", "off")
	}
	if f.Kind != "" {
		v.Set("kind", f.Kind)
	}
	if f.Instance != "" {
		v.Set("instance", f.Instance)
	}
	if f.Person != "" {
		v.Set("person", f.Person)
	}
	if sortBy != "" {
		v.Set("sort", sortBy)
	}
	if offset > 0 {
		v.Set("offset", strconv.Itoa(offset))
	}
	return "?" + v.Encode()
}

// autoDeleteSuggest answers the catalog's search box as you type, with titles
// from the same Sonarr and Radarr list the page shows.
func (s *Server) autoDeleteSuggest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typed := strings.TrimSpace(q.Get("q"))
	if len(typed) > 100 {
		typed = typed[:100]
	}
	f := catalogFilter(q)
	hints, err := s.st.SuggestTitles(r.Context(), typed, f.Kind, f.Instance, 8)
	if err != nil {
		s.fail(w, err)
		return
	}
	if hints == nil {
		hints = []store.TitleHint{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"titles": hints})
}

// autoDeleteRules saves every changed row of the catalog page at once. Each
// show or movie keeps its own people and its own wait.
func (s *Server) autoDeleteRules(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/autodelete", "Could not read the form.")
		return
	}
	to := "/autodelete"
	if q := r.FormValue("return"); strings.HasPrefix(q, "?") {
		to += q
	}
	fallback := splitPeople(r.FormValue("default_people"))
	if len(fallback) == 0 {
		users, _ := s.visibleUsers(r.Context())
		if u := s.defaultUser(users); u != "" {
			fallback = []string{u}
		}
	}
	// The wait newly ticked titles start with is remembered for next time.
	opts := s.eng.AutoDeleteOptions(r.Context())
	newWait := opts.NewWaitMinutes()
	if n, err := strconv.Atoi(r.PostForm.Get("default_grace")); err == nil && n >= 0 && n != newWait {
		newWait = n
		opts.SetNewWaitMinutes(n)
		if err := s.eng.SetAutoDeleteOptions(r.Context(), opts); err != nil {
			s.fail(w, err)
			return
		}
	}
	saved, on, asap, failed, shows := 0, 0, 0, 0, 0
	var changed []string
	for _, key := range r.PostForm["row"] {
		instance, idText, ok := strings.Cut(key, "|")
		id, err := strconv.ParseInt(idText, 10, 64)
		if !ok || err != nil {
			continue
		}
		enabled := r.PostForm.Get("on|"+key) == "1"
		whole := r.PostForm.Get("whole|"+key) == "1"
		people := splitPeople(r.PostForm.Get("people|" + key))
		if (enabled || whole) && len(people) == 0 {
			people = fallback // ticked with nobody chosen: the default people
		}
		grace, err := strconv.Atoi(r.PostForm.Get("grace|" + key))
		if err != nil || grace < 0 {
			grace = newWait
		}
		// Left out by an older page: it keeps what it has.
		now, err := s.st.DeleteRuleOf(r.Context(), instance, id)
		if err != nil {
			failed++
			continue
		}
		keep := now.KeepLast
		if n, err := strconv.Atoi(r.PostForm.Get("keep|" + key)); err == nil && n >= 0 && n <= store.MaxKeepLast {
			keep = n
		}
		was := r.PostForm.Get("was|" + key)
		if ruleSig(enabled, whole, people, grace, keep) == was {
			continue
		}
		if !now.Enabled && !now.WholeSeries && len(now.Users) == 0 {
			now.GraceMinutes = opts.NewWaitMinutes() // as the page showed it
		}
		// Frontarr, or another tab, changed it after this page was opened.
		if cur := ruleSig(now.Enabled, now.WholeSeries, now.Users, now.GraceMinutes, now.KeepLast); was != "" && cur != was && (now.Enabled || now.WholeSeries || len(now.Users) > 0) {
			changed = append(changed, now.Title)
			continue
		}
		if keep != now.KeepLast {
			if err := s.st.SetDeleteKeepLast(r.Context(), instance, id, keep); err != nil { // first, so the rule is never on without it
				failed++
				continue
			}
		}
		if err := s.st.SaveDeleteRuleWhole(r.Context(), instance, id, people, enabled, whole, grace); err != nil {
			failed++
			continue
		}
		saved++
		if whole && len(people) > 0 {
			shows++
		}
		if enabled && len(people) > 0 {
			on++
			if grace == 0 {
				asap++
			}
		}
	}
	msg := "No changes to save."
	if saved > 0 {
		msg = "Saved " + strconv.Itoa(saved) + plural(saved, " title", " titles") + "."
		if on > 0 {
			msg += " " + strconv.Itoa(on) + " will be deleted after " + plural(on, "its", "their") + " people watch, while the master switch is on."
		}
		if shows > 0 {
			msg += " " + strconv.Itoa(shows) + plural(shows, " show goes", " shows go") + " as a whole, from Sonarr too, once every episode is watched and the show has ended."
		}
		if asap > 0 {
			msg += " " + strconv.Itoa(asap) + " with a wait of 0 " + plural(asap, "goes", "go") + " as soon as " + plural(asap, "it has", "they have") + " been watched."
		}
	}
	if len(changed) > 0 {
		msg += " Not saved, because it was changed somewhere else since this page was opened: " + strings.Join(changed[:min(5, len(changed))], ", ") + ". It shows what is set now."
	}
	if failed > 0 {
		msg += " " + strconv.Itoa(failed) + " couldn't be saved because " + plural(failed, "it is", "they are") + " no longer in Sonarr or Radarr."
	}
	s.flash(w, r, to, msg)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (s *Server) autoDeleteRule(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/autodelete", "Could not read the form.")
		return
	}
	id, _ := strconv.ParseInt(r.FormValue("arr_id"), 10, 64)
	grace, err := strconv.Atoi(r.FormValue("grace"))
	if err != nil || grace < 0 {
		grace = 24 * 60
	}
	users := r.PostForm["users"]
	enabled := r.FormValue("enabled") == "1"
	if err := s.st.SaveDeleteRule(r.Context(), r.FormValue("instance"), id, users, enabled, grace); err != nil {
		s.flash(w, r, "/autodelete", "Not saved: "+err.Error()+".")
		return
	}
	msg := "Saved. This title won't be deleted."
	if enabled && len(users) > 0 {
		msg = "Saved. Files are removed after all " + strconv.Itoa(len(users)) + " chosen users watch them, while the master switch is on."
	} else if enabled {
		msg = "Saved but left off: choose at least one user."
	}
	to := "/autodelete"
	if q := r.FormValue("return"); strings.HasPrefix(q, "?") {
		to += q
	}
	s.flash(w, r, to, msg)
}

// saveTitleDelete saves one title's choice from its own page and says, in
// a sentence, what will now happen. Only known people can be chosen.
func (s *Server) saveTitleDelete(r *http.Request) (string, error) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		return "", errors.New("Could not read the form.")
	}
	instance := r.FormValue("instance")
	id, _ := strconv.ParseInt(r.FormValue("arr_id"), 10, 64)
	rule, err := s.st.DeleteRuleOf(ctx, instance, id)
	if err != nil {
		return "", errors.New("That title is no longer in Sonarr or Radarr.")
	}
	known := s.knownUsers(ctx)
	var users []string
	for _, list := range r.PostForm["users"] {
		for _, u := range splitPeople(list) {
			for _, k := range known {
				if strings.EqualFold(k, u) && !slices.Contains(users, k) {
					users = append(users, k)
				}
			}
		}
	}
	enabled := r.FormValue("enabled") == "1"
	whole := r.FormValue("whole") == "1" && rule.Kind == "series"
	if (enabled || whole) && len(users) == 0 {
		return "", errors.New("Tick who has to watch it first.")
	}
	grace, err := strconv.Atoi(r.FormValue("grace"))
	if err != nil || grace < 0 || grace > 365*24*60 {
		grace = s.eng.AutoDeleteOptions(ctx).NewWaitMinutes()
	}
	keepLast := rule.KeepLast
	if v := r.FormValue("keep_last"); v != "" && rule.Kind == "series" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > store.MaxKeepLast {
			return "", errors.New("Keep the newest: a number from 0 to " + strconv.Itoa(store.MaxKeepLast) + ".")
		}
		if err := s.st.SetDeleteKeepLast(ctx, instance, id, n); err != nil {
			return "", errors.New("Not saved: " + err.Error() + ".")
		}
		keepLast = n
	}
	if err := s.st.SaveDeleteRuleWhole(ctx, instance, id, users, enabled, whole, grace); err != nil {
		return "", errors.New("Not saved: " + err.Error() + ".")
	}
	who := peopleNames(strings.Join(users, ", "))
	var msg string
	switch {
	case enabled && whole:
		msg = "Saved. Each episode is deleted after " + who + " " + plural(len(users), "watches", "watch") + " it, and the whole show goes once it's finished."
	case whole:
		msg = "Saved. The whole show is deleted once " + who + " " + plural(len(users), "has", "have") + " watched every episode and the show has ended."
	case enabled && rule.Kind == "series":
		msg = "Saved. Each episode is deleted after " + who + " " + plural(len(users), "watches", "watch") + " it."
	case enabled:
		msg = "Saved. It's deleted after " + who + " " + plural(len(users), "watches", "watch") + " it."
	default:
		return "Saved. " + rule.Title + " won't be deleted.", nil
	}
	if enabled && keepLast > 0 {
		msg += " The newest " + strconv.Itoa(keepLast) + " " + plural(keepLast, "episode always stays", "episodes always stay") + "."
	}
	if !s.eng.AutoDeleteOn(ctx) {
		msg += " Auto-delete is switched off, so nothing happens until it's on."
	}
	return msg, nil
}

// autoDeleteTitle is the Auto-delete form on a show's or movie's page.
func (s *Server) autoDeleteTitle(w http.ResponseWriter, r *http.Request) {
	msg, err := s.saveTitleDelete(r)
	if err != nil {
		msg = err.Error()
	}
	s.flash(w, r, backTo(r, "/autodelete"), msg)
}

// apiTitleDelete is the same save for the apps.
func (s *Server) apiTitleDelete(w http.ResponseWriter, r *http.Request) {
	msg, err := s.saveTitleDelete(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, M{"ok": true, "message": msg})
}

func scopeMode(v string) string {
	if v == "include" || v == "exclude" {
		return v
	}
	return "all"
}

func (s *Server) autoDeleteSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/autodelete", "Could not read the form.")
		return
	}
	sc := core.DeleteScope{ServerMode: scopeMode(r.FormValue("server_mode")), Servers: r.PostForm["servers"],
		LibraryMode: scopeMode(r.FormValue("library_mode")), Libraries: r.PostForm["libraries"]}
	if err := s.eng.SetAutoDeleteScope(r.Context(), sc); err != nil {
		s.fail(w, err)
		return
	}
	opts := core.DeleteOptions{Tag: strings.TrimSpace(r.FormValue("tag")), TagUsers: r.PostForm["tag_users"], KeepInPlaylists: r.FormValue("keep_in_playlists") == "1",
		WaitMinutes: s.eng.AutoDeleteOptions(r.Context()).WaitMinutes, WaitHours: s.eng.AutoDeleteOptions(r.Context()).WaitHours, WaitDays: s.eng.AutoDeleteOptions(r.Context()).WaitDays}
	if err := s.eng.SetAutoDeleteOptions(r.Context(), opts); err != nil {
		s.fail(w, err)
		return
	}
	on := r.FormValue("master") == "1"
	if err := s.eng.SetAutoDelete(r.Context(), on); err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("auto-delete settings changed", "on", on)
	if on {
		// Check now rather than at the next round: anything already past its
		// wait goes within a minute or two.
		s.eng.Jobs.Start(s.eng.Context(), "auto-delete", s.eng.RunAutoDeleteOnce)
		s.flash(w, r, "/autodelete", "Auto-delete is ON. Anything already past its wait is deleted in a minute or two; from now on each title goes its number of minutes after it's watched.")
		return
	}
	s.flash(w, r, "/autodelete", "Auto-delete is off. Nothing will be deleted.")
}

func (s *Server) autoDeleteRun(w http.ResponseWriter, r *http.Request) {
	s.eng.ForgetDeleteFailures() // pressed after fixing a cause: try those again now
	s.eng.Jobs.Start(s.eng.Context(), "auto-delete", s.eng.RunAutoDeleteOnce)
	back(w, r, "/autodelete")
}

// autoDeleteNow deletes the files ticked on the preview at once, skipping
// the wait. Each is checked again before it is touched.
func (s *Server) autoDeleteNow(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/autodelete?preview=1", "Could not read the form.")
		return
	}
	keys := r.PostForm["key"]
	if len(keys) == 0 {
		s.flash(w, r, "/autodelete?preview=1", "Nothing was ticked, so nothing was deleted.")
		return
	}
	s.log.Info("delete now requested", "files", len(keys))
	if !s.eng.Jobs.Start(s.eng.Context(), "delete now", func(ctx context.Context, report func(string)) error {
		return s.eng.DeleteNow(ctx, keys, report)
	}) {
		s.flash(w, r, "/autodelete?preview=1", "A delete is already running. Wait for it to finish, then try again.")
		return
	}
	s.flash(w, r, "/autodelete", "Deleting "+strconv.Itoa(len(keys))+plural(len(keys), " file", " files")+" now. Progress is under Jobs below, and each one is listed in Auto-Delete History.")
}

// autoDeleteKeep takes one file off the schedule for good, or allows it again.
func (s *Server) autoDeleteKeep(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := r.FormValue("key")
	if r.FormValue("allow") == "1" {
		if err := s.eng.AllowFile(ctx, key); err != nil {
			s.fail(w, err)
			return
		}
		s.flash(w, r, "/autodelete?preview=1", "That file can be deleted again once it meets its rule and waits its turn.")
		return
	}
	if err := s.eng.KeepFile(ctx, key, r.FormValue("source"), r.FormValue("title"), r.FormValue("item")); err != nil {
		s.flash(w, r, "/autodelete?preview=1", "Not kept: "+err.Error()+".")
		return
	}
	s.flash(w, r, "/autodelete?preview=1", "Kept. "+r.FormValue("title")+" "+r.FormValue("item")+" won't be deleted.")
}

// autoDeleteDVR saves which Plex DVR recordings may be deleted after watching.
func (s *Server) autoDeleteDVR(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/autodelete", "Could not read the form.")
		return
	}
	grace, err := strconv.Atoi(r.FormValue("grace"))
	if err != nil || grace < 0 {
		grace = 24 * 60
	}
	rules := core.DVRRules{Libraries: r.PostForm["libraries"], Users: r.PostForm["users"], Whole: r.FormValue("whole") == "1",
		Shows: r.PostForm["shows"], GraceMinutes: grace, NoReplace: r.FormValue("replace") != "1"}
	if err := s.eng.SetDVRRules(r.Context(), rules); err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("auto-delete DVR rules changed", "libraries", len(rules.Libraries), "shows", len(rules.Shows), "whole", rules.Whole)
	switch {
	case len(rules.Libraries) == 0:
		s.flash(w, r, "/autodelete#dvr", "Saved. No library is marked as DVR, so no recordings will be deleted.")
	case len(rules.Users) == 0:
		s.flash(w, r, "/autodelete#dvr", "Saved, but nothing will be deleted until you choose who must watch first.")
	case !rules.Whole && len(rules.Shows) == 0:
		s.flash(w, r, "/autodelete#dvr", "Saved. Now pick the shows whose recordings may be deleted.")
	default:
		s.flash(w, r, "/autodelete#dvr", "Saved. Watched recordings are deleted from Plex after the wait, while the master switch is on.")
	}
}

// autoDeleteDVRDupes turns on or off removing a DVR recording once Sonarr's
// copy of the episode is in Plex.
func (s *Server) autoDeleteDVRDupes(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/autodelete#dvr-dupes", "Could not read the form.")
		return
	}
	on := r.FormValue("on") == "1"
	if err := s.eng.SetDVRDupes(r.Context(), on); err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("removing DVR recordings Sonarr has copies of", "on", on)
	if !on {
		s.flash(w, r, "/autodelete#dvr-dupes", "Off. Recordings stay when Sonarr downloads the same episode.")
		return
	}
	if len(s.eng.DVRRules(r.Context()).Libraries) == 0 {
		s.flash(w, r, "/autodelete#dvr", "On, but no library is marked as holding DVR recordings yet, so nothing will be removed. Tick them below.")
		return
	}
	s.flash(w, r, "/autodelete#dvr-dupes", "On. From now on, when Sonarr downloads an episode the DVR recorded, the recording is removed from Plex once Sonarr's copy is in Plex. Recordings already there stay until you clean them up.")
}

// autoDeleteDVRDupesClean removes the recordings Sonarr already has copies
// of in Plex, as a job.
func (s *Server) autoDeleteDVRDupesClean(w http.ResponseWriter, r *http.Request) {
	s.log.Info("clean up of DVR recordings Sonarr has copies of requested")
	if !s.eng.Jobs.Start(s.eng.Context(), "remove DVR copies", s.eng.CleanDVRDupes) {
		s.flash(w, r, "/autodelete#dvr-dupes", "That is already running. Wait for it to finish.")
		return
	}
	s.flash(w, r, "/autodelete#dvr-dupes", "Removing the DVR recordings Sonarr has copies of. Progress is under Jobs, and each one is listed in Auto-Delete History.")
}

func readyDupes(ds []core.DVRDupe) int {
	n := 0
	for _, d := range ds {
		if d.State == core.DupeReady {
			n++
		}
	}
	return n
}

func dvrShowsIf(ctx context.Context, s *Server, ready bool) []store.PlexEntry {
	if !ready {
		return nil
	}
	return s.eng.DVRShows(ctx)
}
