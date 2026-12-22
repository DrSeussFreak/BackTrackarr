package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// When Plex's DVR records an episode and Sonarr then downloads the same one,
// Plex ends up with two copies. With this switched on, the recording is
// deleted from Plex once Sonarr's file is in Plex too. It is off until the
// owner turns it on (Auto-delete, Plex DVR recordings).
//
// Deleting DVR recordings is the one change BackTrackarr makes to Plex, and
// this keeps to the same fences as the rest of DVR auto-delete:
//
//   - only .ts files in the libraries marked as holding DVR recordings, and
//     never one inside a folder Sonarr uses;
//   - the same show (by name), and the same season and episode, or the same
//     air date, as an episode Sonarr has a file for;
//   - Sonarr's file must already be in Plex, as its own item outside the DVR
//     libraries, with the same file name Sonarr gives. Until it is, the
//     recording waits and is tried again;
//   - never while the episode is playing;
//   - a recording that shares its Plex entry with another file is left
//     alone, because deleting the entry would delete both files;
//   - both copies are read again from Plex just before the delete.
//
// Unlike the watched-recordings rule, this doesn't wait for anyone to watch:
// the point is to keep one copy, and Sonarr's copy is checked to be in Plex.

const (
	dvrDupesOnKey   = "dvr_dupes|on"
	dvrDupesWaitKey = "dvr_dupes|waiting" // imports whose Sonarr copy isn't in Plex yet
)

var (
	dvrDupesRetry  = 5 * time.Minute // how often waiting imports are tried again; tests change it
	dvrDupesGiveUp = 48 * time.Hour  // an import still not in Plex after this is dropped
)

// DVR duplicate states.
const (
	DupeReady   = "ready"   // would be deleted now
	DupeWaiting = "waiting" // Sonarr has it, but its file isn't in Plex yet
	DupePlaying = "playing" // on screen now: it goes after
	DupeShared  = "shared"  // the recording shares its Plex entry with another file: left alone
)

// DVRDupe is one recording of an episode Sonarr has its own copy of.
type DVRDupe struct {
	Show     string // as Plex names the recording's show
	Item     string // Sonarr's season and episode, S01E02
	Library  string // the DVR library
	PlexKey  string // the recording
	File     string
	CopyKey  string // Sonarr's copy, as Plex has it
	Copy     string
	Instance string // the Sonarr instance
	SeriesID int64
	Season   int
	Episode  int
	ByDate   bool // matched by air date, not by season and episode
	State    string
	Note     string
}

// DVRDupesOn says whether recordings are removed once Sonarr's copy is in.
func (e *Engine) DVRDupesOn(ctx context.Context) bool {
	v, _ := e.st.GetKV(ctx, dvrDupesOnKey)
	return v == "1"
}

func (e *Engine) SetDVRDupes(ctx context.Context, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	return e.st.SetKV(ctx, dvrDupesOnKey, v)
}

// sonarrEp is one of Sonarr's episodes that has a file.
type sonarrEp struct {
	Season, Episode int
	AirDate         string // 2006-01-02
	File            string
}

// sonarrEpisodesWithFiles asks Sonarr, fresh, for a series' episodes that
// have a file, with their air dates.
func (e *Engine) sonarrEpisodesWithFiles(ctx context.Context, s store.ArrItem) ([]sonarrEp, error) {
	a, err := e.arr(s.Instance)
	if err != nil {
		return nil, err
	}
	q := url.Values{"seriesId": {strconv.FormatInt(s.ArrID, 10)}}
	var eps []struct {
		Season  int    `json:"seasonNumber"`
		Episode int    `json:"episodeNumber"`
		AirDate string `json:"airDate"`
		HasFile bool   `json:"hasFile"`
		FileID  int64  `json:"episodeFileId"`
	}
	if err := a.do(ctx, http.MethodGet, "/episode", q, nil, &eps); err != nil {
		return nil, err
	}
	var files []struct {
		ID   int64  `json:"id"`
		Path string `json:"path"`
	}
	if err := a.do(ctx, http.MethodGet, "/episodefile", q, nil, &files); err != nil {
		return nil, err
	}
	paths := map[int64]string{}
	for _, f := range files {
		paths[f.ID] = f.Path
	}
	var out []sonarrEp
	for _, ep := range eps {
		if ep.HasFile && ep.FileID != 0 && paths[ep.FileID] != "" {
			out = append(out, sonarrEp{ep.Season, ep.Episode, ep.AirDate, paths[ep.FileID]})
		}
	}
	return out, nil
}

// matchSonarrEp finds Sonarr's episode for a recording: by season and
// episode, else by air date when exactly one of Sonarr's episodes aired
// that day (a double episode on one date is too unsure).
func matchSonarrEp(eps []sonarrEp, season, episode int, aired string) (sonarrEp, bool, bool) {
	for _, ep := range eps {
		if ep.Season == season && ep.Episode == episode && (season > 0 || episode > 0) {
			return ep, false, true
		}
	}
	if len(aired) < 10 {
		return sonarrEp{}, false, false
	}
	var found []sonarrEp
	for _, ep := range eps {
		if ep.AirDate != "" && ep.AirDate == aired[:10] {
			found = append(found, ep)
		}
	}
	if len(found) == 1 {
		return found[0], true, true
	}
	return sonarrEp{}, false, false
}

// plexCopies finds Sonarr's copy of an episode in Plex, live, outside the
// DVR libraries. The libraries and each show's episodes are read once per
// check.
type plexCopies struct {
	e        *Engine
	dvrLibs  []string
	sections []plex.Section
	read     bool
	shows    map[string][]*plex.LibItem // search name -> episodes of the matching shows
}

func (pc *plexCopies) find(ctx context.Context, names []string, ep sonarrEp) (*plex.LibItem, error) {
	if !pc.read {
		secs, err := pc.e.plex.Sections(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range secs {
			if s.Type == "show" && !inList(pc.dvrLibs, s.Title) {
				pc.sections = append(pc.sections, s)
			}
		}
		pc.read, pc.shows = true, map[string][]*plex.LibItem{}
	}
	for _, name := range names {
		search := name
		if i := strings.LastIndex(search, " ("); i > 0 && strings.HasSuffix(search, ")") {
			search = search[:i]
		}
		leaves, seen := pc.shows[strings.ToLower(search)]
		if !seen {
			for _, sec := range pc.sections {
				raws, _, err := pc.e.plex.Page(ctx, "/library/sections/"+url.PathEscape(sec.Key)+"/all",
					url.Values{"type": {"2"}, "title": {search}}, 0, 50)
				if err != nil {
					return nil, err
				}
				for _, raw := range raws {
					sh, err := plex.ParseLibItem(raw)
					if err != nil || sh.RatingKey == "" || showKey(sh.Title) != showKey(name) {
						continue
					}
					got, err := pc.e.plex.Leaves(ctx, sh.RatingKey)
					if err != nil && !errors.Is(err, plex.ErrNotFound) {
						return nil, err
					}
					leaves = append(leaves, got...)
				}
			}
			pc.shows[strings.ToLower(search)] = leaves
		}
		for _, l := range leaves {
			if l.Type != "episode" || l.ParentIndex != ep.Season || l.Index != ep.Episode {
				continue
			}
			if l.LibrarySectionTitle != "" && inList(pc.dvrLibs, l.LibrarySectionTitle) {
				continue
			}
			for _, f := range l.Files() {
				if sameFileName(f, ep.File) {
					return l, nil
				}
			}
		}
	}
	return nil, nil
}

// dupeKey names one of Sonarr's episodes.
func dupeKey(instance string, series int64, season, episode int) string {
	return fmt.Sprintf("%s|%d|%d|%d", instance, series, season, episode)
}

// findDVRDupes lists the recordings in the DVR libraries of episodes Sonarr
// has its own file for, and what would happen to each now. With only set,
// just those of Sonarr's episodes (by dupeKey) are looked at.
func (e *Engine) findDVRDupes(ctx context.Context, only map[string]bool) ([]DVRDupe, []string) {
	rules := e.DVRRules(ctx)
	if e.plex == nil {
		return nil, []string{"Plex isn't connected."}
	}
	if len(rules.Libraries) == 0 {
		return nil, []string{"No Plex library is marked as holding DVR recordings yet."}
	}
	recs, err := e.st.Recordings(ctx, rules.Libraries)
	if err != nil {
		return nil, []string{"The Plex archive couldn't be read."}
	}
	folders, err := e.st.SonarrFolders(ctx)
	if err != nil {
		return nil, []string{"Sonarr's folders couldn't be read."}
	}
	series, err := e.st.SonarrSeries(ctx)
	if err != nil {
		return nil, []string{"Sonarr's shows couldn't be read."}
	}
	byShow := map[string]store.ArrItem{}
	for _, s := range series {
		byShow[showKey(s.Title)] = s
	}
	wanted := func(s store.ArrItem) bool {
		if only == nil {
			return true
		}
		prefix := fmt.Sprintf("%s|%d|", s.Instance, s.ArrID)
		for k := range only {
			if strings.HasPrefix(k, prefix) {
				return true
			}
		}
		return false
	}
	// Sonarr is asked once per series, a few at a time.
	type have struct {
		eps []sonarrEp
		err error
	}
	asked := map[string]*have{}
	var toAsk []store.ArrItem
	var mine []store.Recording
	for _, r := range recs {
		s, ok := byShow[showKey(r.Show)]
		if !ok || !wanted(s) || dvrFileProblem(r.File, folders) != "" {
			continue
		}
		mine = append(mine, r)
		key := fmt.Sprintf("%s|%d", s.Instance, s.ArrID)
		if asked[key] == nil {
			asked[key] = &have{}
			toAsk = append(toAsk, s)
		}
	}
	if len(mine) == 0 {
		return nil, nil
	}
	eachAtOnce(len(toAsk), func(i int) {
		h := asked[fmt.Sprintf("%s|%d", toAsk[i].Instance, toAsk[i].ArrID)]
		h.eps, h.err = e.sonarrEpisodesWithFiles(ctx, toAsk[i])
	})
	// The recordings are read again from Plex, 50 at a time: the archive can
	// be behind, and the air date and every file of each are needed.
	items := map[string]*plex.LibItem{}
	for start := 0; start < len(mine); start += 50 {
		part := mine[start:min(start+50, len(mine))]
		keys := make([]string, len(part))
		for i, r := range part {
			keys[i] = r.RatingKey
		}
		raws, err := e.plex.MetadataRaw(ctx, keys)
		if err != nil && !errors.Is(err, plex.ErrNotFound) {
			return nil, []string{"Plex couldn't be reached, so no recordings were checked."}
		}
		for _, raw := range raws {
			if it, err := plex.ParseLibItem(raw); err == nil {
				items[it.RatingKey] = it
			}
		}
	}
	playing, err := e.st.PlayingEpisodes(ctx)
	if err != nil {
		return nil, []string{"What is playing now couldn't be read, so no recordings were checked."}
	}
	copies := &plexCopies{e: e, dvrLibs: rules.Libraries}
	var out []DVRDupe
	var problems []string
	told := map[string]bool{}
	for _, r := range mine {
		s := byShow[showKey(r.Show)]
		h := asked[fmt.Sprintf("%s|%d", s.Instance, s.ArrID)]
		if h.err != nil {
			if !told[s.Title] {
				told[s.Title] = true
				problems = append(problems, r.Show+": couldn't ask "+s.Instance+" which episodes it has, so its recordings were left alone.")
			}
			continue
		}
		it := items[r.RatingKey]
		if it == nil {
			_ = e.st.MarkPlexItemGone(ctx, r.RatingKey) // already gone from Plex
			continue
		}
		ep, byDate, ok := matchSonarrEp(h.eps, it.ParentIndex, it.Index, it.OriginallyAvailableAt)
		if !ok || sameFileName(ep.File, r.File) {
			continue // Sonarr has no copy, or its copy is this very recording
		}
		if only != nil && !only[dupeKey(s.Instance, s.ArrID, ep.Season, ep.Episode)] {
			continue
		}
		d := DVRDupe{Show: r.Show, Item: fmt.Sprintf("S%02dE%02d", ep.Season, ep.Episode), Library: r.Section, PlexKey: r.RatingKey,
			File: it.File(), Instance: s.Instance, SeriesID: s.ArrID, Season: ep.Season, Episode: ep.Episode, ByDate: byDate}
		switch {
		case len(it.Files()) != 1:
			d.State, d.Note = DupeShared, "Plex keeps this recording together with another file, so deleting it would delete both. Left alone."
		case dvrFileProblem(it.File(), folders) != "":
			continue
		default:
			c, err := copies.find(ctx, []string{s.Title, r.Show}, ep)
			if err != nil {
				return out, append(problems, "Plex couldn't be searched for Sonarr's copies, so nothing more was checked.")
			}
			switch {
			case c == nil:
				d.State, d.Note = DupeWaiting, s.Instance+" has it, but its file isn't in Plex yet."
			case recordingPlaying(playing, r.Show, it.ParentIndex, it.Index, it.GUID) || recordingPlaying(playing, r.Show, ep.Season, ep.Episode, c.GUID):
				d.CopyKey, d.Copy = c.RatingKey, c.File()
				d.State, d.Note = DupePlaying, "Playing now. It goes once nobody is watching it."
			default:
				d.CopyKey, d.Copy = c.RatingKey, c.File()
				d.State, d.Note = DupeReady, s.Instance+"'s copy is in Plex: "+c.LibrarySectionTitle
				if c.LibrarySectionTitle == "" {
					d.Note = s.Instance + "'s copy is in Plex."
				}
			}
		}
		out = append(out, d)
	}
	return out, problems
}

// DVRDupesPreview lists what removing recordings Sonarr has copies of would
// do now. Nothing is deleted.
func (e *Engine) DVRDupesPreview(ctx context.Context) ([]DVRDupe, []string) {
	return e.findDVRDupes(ctx, nil)
}

// removeDVRDupe reads both copies from Plex once more and deletes the
// recording only if nothing changed: the same episode, still a lone .ts file
// in a DVR library, nobody watching, and Sonarr's copy still in Plex.
func (e *Engine) removeDVRDupe(ctx context.Context, d DVRDupe) error {
	if e.plex == nil {
		return errors.New("Plex isn't connected")
	}
	rules := e.DVRRules(ctx)
	raws, err := e.plex.MetadataRaw(ctx, []string{d.PlexKey, d.CopyKey})
	if err != nil && !errors.Is(err, plex.ErrNotFound) {
		return err
	}
	var rec, cp *plex.LibItem
	for _, raw := range raws {
		it, err := plex.ParseLibItem(raw)
		if err != nil {
			continue
		}
		switch it.RatingKey {
		case d.PlexKey:
			rec = it
		case d.CopyKey:
			cp = it
		}
	}
	if rec == nil {
		_ = e.st.MarkPlexItemGone(ctx, d.PlexKey)
		return errAlreadyGone
	}
	folders, err := e.st.SonarrFolders(ctx)
	if err != nil {
		return err
	}
	switch {
	case rec.Type != "episode" || !strings.EqualFold(rec.GrandparentTitle, d.Show):
		return errors.New("Plex now has something else under that id")
	case !inList(rules.Libraries, rec.LibrarySectionTitle):
		return errors.New("it is no longer in a DVR library")
	case len(rec.Files()) != 1 || rec.File() != d.File:
		return errors.New("its files changed")
	case dvrFileProblem(rec.File(), folders) != "":
		return errors.New(dvrFileProblem(rec.File(), folders))
	case cp == nil || cp.File() != d.Copy || inList(rules.Libraries, cp.LibrarySectionTitle):
		return errNoLongerReady
	}
	playing, err := e.st.PlayingEpisodes(ctx)
	if err != nil {
		return err
	}
	if recordingPlaying(playing, d.Show, rec.ParentIndex, rec.Index, rec.GUID) || recordingPlaying(playing, d.Show, d.Season, d.Episode, cp.GUID) {
		return errStillPlaying
	}
	if err := e.plex.DeleteRecording(ctx, d.PlexKey); err != nil {
		if errors.Is(err, plex.ErrUnauthorized) || strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "403") {
			return errors.New("Plex refused. Turn on Allow media deletion in Plex under Settings, Library")
		}
		return err
	}
	_ = e.st.MarkPlexItemGone(ctx, d.PlexKey)
	what := d.Show + " " + d.Item
	e.log.Info("removed a DVR recording: Sonarr's copy is in Plex", "show", d.Show, "episode", d.Item, "file", d.File, "sonarr_copy", d.Copy)
	_ = e.st.LogDelete(ctx, store.DeleteLogRow{At: time.Now().Unix(), Instance: "Plex DVR: " + d.Library, Title: d.Show, Item: d.Item,
		Status: "deleted: " + d.Instance + "'s copy is in Plex"})
	e.Notify(Notice{Event: "deleted", Title: what, URL: "/autodelete", About: &NoticeAbout{Kind: "show", Title: d.Show}, Dedupe: "dvrdupe|" + d.PlexKey,
		Description: "Removed the DVR copy of " + what + "; Sonarr's copy is in.",
		Fields:      [][2]string{{"From", "Plex DVR: " + d.Library}}})
	return nil
}

// errStillPlaying: the episode started playing between the check and the
// delete. It is tried again later.
var errStillPlaying = errors.New("it is playing")

// CleanDVRDupes removes every recording that is ready to go now, for the
// "Clean up the ones already there" button. It runs as a job.
func (e *Engine) CleanDVRDupes(ctx context.Context, report func(string)) error {
	found, problems := e.findDVRDupes(ctx, nil)
	var removed, failed int
	for _, d := range found {
		if d.State != DupeReady {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch err := e.removeDVRDupe(ctx, d); {
		case err == nil:
			removed++
		case errors.Is(err, errAlreadyGone), errors.Is(err, errNoLongerReady), errors.Is(err, errStillPlaying):
		default:
			failed++
			e.log.Warn("couldn't remove a DVR recording Sonarr has a copy of", "show", d.Show, "episode", d.Item, "err", err)
			problems = append(problems, d.Show+" "+d.Item+": "+err.Error())
		}
		report("Removed " + plural(removed, "recording"))
	}
	msg := "Removed " + plural(removed, "DVR recording") + " that Sonarr has copies of."
	report(msg)
	if failed > 0 {
		return errors.New(msg + " " + strings.Join(problems, " "))
	}
	return nil
}

// waitingImport is one episode Sonarr imported whose recording is still
// waiting for Sonarr's file to show up in Plex.
type waitingImport struct {
	Instance string `json:"instance"`
	Series   int64  `json:"series"`
	Season   int    `json:"season"`
	Episode  int    `json:"episode"`
	Since    int64  `json:"since"`
}

func (e *Engine) waitingImports(ctx context.Context) []waitingImport {
	var out []waitingImport
	if v, _ := e.st.GetKV(ctx, dvrDupesWaitKey); v != "" {
		_ = json.Unmarshal([]byte(v), &out)
	}
	return out
}

func (e *Engine) setWaitingImports(ctx context.Context, w []waitingImport) {
	b, _ := json.Marshal(w)
	if len(w) == 0 {
		b = nil
	}
	_ = e.st.SetKV(ctx, dvrDupesWaitKey, string(b))
}

// dvrDupesAfterImport runs on each Sonarr import. While the switch is on,
// the imported episodes are noted; the next check (within dvrDupesRetry)
// removes a recording of them once Sonarr's file is in Plex.
func (e *Engine) dvrDupesAfterImport(ctx context.Context, instance string, body []byte) {
	a, err := e.arr(instance)
	if err != nil || a.inst.Kind != "sonarr" || !e.DVRDupesOn(ctx) {
		return
	}
	var p struct {
		EventType string `json:"eventType"`
		Series    *struct {
			ID int64 `json:"id"`
		} `json:"series"`
		Episodes []struct {
			Season  int `json:"seasonNumber"`
			Episode int `json:"episodeNumber"`
		} `json:"episodes"`
	}
	if json.Unmarshal(body, &p) != nil || p.EventType != "Download" || p.Series == nil || p.Series.ID <= 0 || len(p.Episodes) == 0 {
		return
	}
	e.dvrDupesMu.Lock()
	defer e.dvrDupesMu.Unlock()
	w := e.waitingImports(ctx)
	have := map[string]bool{}
	for _, x := range w {
		have[dupeKey(x.Instance, x.Series, x.Season, x.Episode)] = true
	}
	for _, ep := range p.Episodes {
		if !have[dupeKey(instance, p.Series.ID, ep.Season, ep.Episode)] {
			w = append(w, waitingImport{instance, p.Series.ID, ep.Season, ep.Episode, time.Now().Unix()})
		}
	}
	e.setWaitingImports(ctx, w)
}

// checkDVRDupes tries the waiting imports again: a recording whose Sonarr
// copy is now in Plex is removed; one still waiting or playing is kept for
// the next check; anything else, or older than dvrDupesGiveUp, is dropped.
func (e *Engine) checkDVRDupes(ctx context.Context) {
	if !e.dvrDupesBusy.CompareAndSwap(false, true) {
		return
	}
	defer e.dvrDupesBusy.Store(false)
	if !e.DVRDupesOn(ctx) {
		return
	}
	e.dvrDupesMu.Lock()
	w := e.waitingImports(ctx)
	e.dvrDupesMu.Unlock()
	if len(w) == 0 {
		return
	}
	only := map[string]bool{}
	for _, x := range w {
		only[dupeKey(x.Instance, x.Series, x.Season, x.Episode)] = true
	}
	found, problems := e.findDVRDupes(ctx, only)
	for _, p := range problems {
		e.log.Warn("DVR recordings Sonarr has copies of: "+p, "waiting", len(w))
	}
	keep := map[string]bool{}
	if len(problems) > 0 { // couldn't check everything: try them all again
		for k := range only {
			keep[k] = true
		}
	}
	for _, d := range found {
		k := dupeKey(d.Instance, d.SeriesID, d.Season, d.Episode)
		switch d.State {
		case DupeWaiting, DupePlaying:
			keep[k] = true
		case DupeReady:
			err := e.removeDVRDupe(ctx, d)
			switch {
			case err == nil, errors.Is(err, errAlreadyGone):
			case errors.Is(err, errStillPlaying), errors.Is(err, errNoLongerReady):
				keep[k] = true
			default:
				keep[k] = true
				e.log.Warn("couldn't remove a DVR recording Sonarr has a copy of", "show", d.Show, "episode", d.Item, "err", err)
				_ = e.st.LogDelete(ctx, store.DeleteLogRow{At: time.Now().Unix(), Instance: "Plex DVR: " + d.Library, Title: d.Show, Item: d.Item,
					Status: "failed: " + err.Error()})
			}
		case DupeShared:
			e.log.Info("left a DVR recording alone: Plex keeps it with another file", "show", d.Show, "episode", d.Item)
		}
	}
	// Imports changed while this ran are kept as they are now.
	e.dvrDupesMu.Lock()
	defer e.dvrDupesMu.Unlock()
	cutoff := time.Now().Add(-dvrDupesGiveUp).Unix()
	var next []waitingImport
	for _, x := range e.waitingImports(ctx) {
		k := dupeKey(x.Instance, x.Series, x.Season, x.Episode)
		switch {
		case !only[k]: // arrived while this ran
			next = append(next, x)
		case keep[k] && x.Since < cutoff:
			e.log.Info("stopped waiting for Sonarr's copy to reach Plex; the recording stays", "instance", x.Instance, "series", x.Series,
				"episode", fmt.Sprintf("S%02dE%02d", x.Season, x.Episode))
		case keep[k]:
			next = append(next, x)
		}
	}
	e.setWaitingImports(ctx, next)
}

// runDVRDupes checks the waiting imports every dvrDupesRetry while the app
// runs.
func (e *Engine) runDVRDupes(ctx context.Context) {
	t := time.NewTicker(dvrDupesRetry)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.checkDVRDupes(ctx)
		}
	}
}
