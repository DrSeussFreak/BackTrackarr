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
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// DVR recordings aren't in Sonarr, so a watched one is deleted from Plex
// itself. This is the one place the app deletes anything from Plex, and it is
// fenced in on every side:
//
//   - only libraries the owner marks as holding DVR recordings;
//   - only the shows the owner picks there (or all of them, if chosen);
//   - only episodes, and only after every chosen person has watched: a play
//     recorded here for that exact Plex item, and Plex's own watched state;
//   - the same waiting time and Keep button as everything else;
//   - read again just before deleting: same show, episode, library and file.
//
// Plex also has to allow it: Settings, Library, "Allow media deletion".

const dvrRulesKey = "autodelete|dvr"

// DVRRules is which recordings may be deleted.
type DVRRules struct {
	Libraries    []string `json:"libraries"`     // Plex libraries that hold recordings
	Users        []string `json:"users"`         // everyone who must watch first
	Whole        bool     `json:"whole"`         // every show in those libraries
	Shows        []string `json:"shows"`         // else these, by Plex library key
	GraceMinutes int      `json:"grace_minutes"` // minutes after the last watch
	// NoReplace turns off: once Sonarr has its own copy of an episode, the .ts
	// recording of it is deleted, watched or not. That is on by default.
	NoReplace bool `json:"no_replace,omitempty"`
}

func (e *Engine) DVRRules(ctx context.Context) DVRRules {
	r := DVRRules{GraceMinutes: 24 * 60}
	if v, _ := e.st.GetKV(ctx, dvrRulesKey); v != "" {
		_ = json.Unmarshal([]byte(v), &r)
		// Saved before waits were in minutes: the same length, in minutes.
		var old struct {
			Days    *int `json:"grace_days"`
			Hours   *int `json:"grace_hours"`
			Minutes *int `json:"grace_minutes"`
		}
		if json.Unmarshal([]byte(v), &old) == nil && old.Minutes == nil {
			switch {
			case old.Hours != nil:
				r.GraceMinutes = *old.Hours * 60
			case old.Days != nil:
				r.GraceMinutes = *old.Days * 24 * 60
			}
		}
	}
	return r
}

func (e *Engine) SetDVRRules(ctx context.Context, r DVRRules) error {
	if r.GraceMinutes < 0 {
		r.GraceMinutes = 0
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return e.st.SetKV(ctx, dvrRulesKey, string(b))
}

// DVRShowsReady says whether DVRShows answers at once. When it doesn't, the
// list is worked out in the background for the next visit.
func (e *Engine) DVRShowsReady(ctx context.Context) bool {
	libs := e.DVRRules(ctx).Libraries
	if len(libs) == 0 || e.st.PlexShowNamesKnown(libs) {
		return true
	}
	if e.dvrShowsBusy.CompareAndSwap(false, true) { // one at a time
		go func() {
			defer e.dvrShowsBusy.Store(false)
			bg, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
			defer done()
			_ = e.DVRShows(bg)
		}()
	}
	return false
}

// DVRShows lists the shows in the chosen DVR libraries, for the page.
func (e *Engine) DVRShows(ctx context.Context) []store.PlexEntry {
	shows, _ := e.st.PlexShowNamesForPage(ctx, e.DVRRules(ctx).Libraries)
	// Plex can list one show twice (a new id after every recording of it was
	// deleted). It is one choice: keep the entry that is already chosen.
	chosen := map[string]bool{}
	for _, k := range e.DVRRules(ctx).Shows {
		chosen[k] = true
	}
	at := map[string]int{}
	out := shows[:0]
	for _, sh := range shows {
		key := strings.ToLower(sh.Section + "|" + sh.Title)
		if i, dup := at[key]; dup {
			if chosen[sh.RatingKey] && !chosen[out[i].RatingKey] {
				out[i] = sh
			}
			continue
		}
		at[key] = len(out)
		out = append(out, sh)
	}
	return out
}

// replacedRecordings finds watched .ts recordings of episodes that Sonarr now
// has its own copy of, in any show in the DVR libraries.
func (e *Engine) replacedRecordings(ctx context.Context) ([]DeleteCandidate, []string) {
	started := time.Now()
	var sonarrTook time.Duration
	var seriesAsked, found int
	defer func() {
		if took := time.Since(started); took > 3*time.Second {
			e.log.Warn("auto-delete: recordings Sonarr has copies of were slow to check", "took", took.Round(time.Millisecond).String(),
				"sonarr", sonarrTook.Round(time.Millisecond).String(), "series", seriesAsked, "recordings", found)
		}
	}()
	rules := e.DVRRules(ctx)
	if rules.NoReplace || e.plex == nil || len(rules.Libraries) == 0 {
		return nil, nil
	}
	recs, err := e.st.Recordings(ctx, rules.Libraries)
	if err != nil || len(recs) == 0 {
		return nil, nil
	}
	sonarr, err := e.st.SonarrFolders(ctx)
	if err != nil {
		return nil, nil
	}
	series, err := e.st.SonarrSeries(ctx)
	if err != nil {
		return nil, nil
	}
	byShow := map[string]store.ArrItem{}
	for _, s := range series {
		byShow[showKey(s.Title)] = s
	}
	// Each series is asked about once, and a few at a time: asking them one
	// after another was most of the preview's wait.
	type have struct {
		files map[[2]int]string
		err   error
	}
	asked := map[string]*have{}
	var toAsk []store.ArrItem
	var keys []string
	for _, r := range recs {
		s, ok := byShow[showKey(r.Show)]
		if !ok || dvrFileProblem(r.File, sonarr) != "" {
			continue
		}
		key := s.Instance + "|" + strconv.FormatInt(s.ArrID, 10)
		if asked[key] == nil {
			asked[key] = &have{files: map[[2]int]string{}}
			toAsk = append(toAsk, s)
			keys = append(keys, key)
		}
	}
	sonarrStart := time.Now()
	eachAtOnce(len(keys), func(i int) {
		h := asked[keys[i]]
		h.files, h.err = e.sonarrFilesRemembered(ctx, toAsk[i])
	})
	sonarrTook, seriesAsked = time.Since(sonarrStart), len(keys)
	var out []DeleteCandidate
	var problems []string
	told := map[string]bool{}
	for _, r := range recs {
		s, ok := byShow[showKey(r.Show)]
		if !ok || dvrFileProblem(r.File, sonarr) != "" {
			continue
		}
		key := s.Instance + "|" + strconv.FormatInt(s.ArrID, 10)
		h := asked[key]
		if h.err != nil {
			if !told[key] { // said once, against the first recording, as before
				told[key] = true
				problems = append(problems, r.Show+": couldn't ask "+s.Instance+" which episodes it has, so its recordings were left alone")
			}
			continue
		}
		theirs, ok := h.files[[2]int{r.Season, r.Episode}]
		if !ok || sameFileName(theirs, r.File) {
			continue // Sonarr has no copy, or its copy is this very recording
		}
		out = append(out, DeleteCandidate{Instance: "Plex DVR: " + r.Section, Kind: "recording", Title: r.Show,
			Item: fmt.Sprintf("S%02dE%02d", r.Season, r.Episode), Key: "plex|" + r.RatingKey, Path: r.File,
			FromPlex: true, PlexKey: r.RatingKey, Replaced: true, Note: s.Instance + " has its own copy, and it has been watched", series: &s})
	}
	found = len(out)
	// A recording nobody has watched is never deleted, whatever Sonarr has:
	// Sonarr's copy can be wrong and get removed, leaving the recording as
	// the only good one. Plex is asked once for all of them.
	if len(out) == 0 {
		return out, problems
	}
	// Plex is asked about up to 50 recordings at a time, and about the
	// other copies of the unwatched ones in one go: one at a time took
	// seconds with many recordings.
	items := map[string]*plex.LibItem{}
	for start := 0; start < len(out); start += 50 {
		part := out[start:min(start+50, len(out))]
		keys := make([]string, len(part))
		for i, c := range part {
			keys[i] = c.PlexKey
		}
		raws, err := e.plex.MetadataRaw(ctx, keys)
		if err != nil && !errors.Is(err, plex.ErrNotFound) {
			return nil, append(problems, "couldn't ask Plex whether recordings Sonarr has copies of were watched, so they were left alone")
		}
		for _, raw := range raws {
			if it, err := plex.ParseLibItem(raw); err == nil {
				items[it.RatingKey] = it
			}
		}
	}
	var unwatched []*plex.LibItem
	for _, it := range items {
		if it.ViewCount == 0 {
			unwatched = append(unwatched, it)
		}
	}
	const owner = "\x00owner"
	var other map[string]map[string]bool
	if len(unwatched) > 0 {
		other = e.otherCopiesWatched(ctx, unwatched, []string{owner}, map[string]*plex.Client{owner: e.plex})
	}
	playing, err := e.st.PlayingEpisodes(ctx)
	if err != nil {
		return nil, append(problems, "couldn't read what is playing now, so recordings Sonarr has copies of were left alone")
	}
	kept := out[:0]
	for _, c := range out {
		it, there := items[c.PlexKey]
		switch {
		case !there:
			_ = e.st.MarkPlexItemGone(ctx, c.PlexKey) // already gone from Plex
		case recordingPlaying(playing, c.Title, it.ParentIndex, it.Index, it.GUID): // on screen: a later check takes it
		case len(it.Files()) > 1: // shares its Plex entry with another file: deleting would take both
		case it.ViewCount > 0 || other[owner][it.GUID]: // this copy or Sonarr's was watched
			kept = append(kept, c)
		}
	}
	return kept, problems
}

// sonarrFilesFor is how long Sonarr's list of a series' episode files is
// remembered. Asking for every series with recordings took most of each
// preview; a deletion always asks again first (deleteRecording).
const sonarrFilesFor = 15 * time.Minute

type rememberedFiles struct {
	at    time.Time
	files map[[2]int]string
}

// sonarrFilesRemembered is sonarrEpisodeFiles, remembered for a while.
func (e *Engine) sonarrFilesRemembered(ctx context.Context, s store.ArrItem) (map[[2]int]string, error) {
	key := s.Instance + "|" + strconv.FormatInt(s.ArrID, 10)
	if v, ok := e.sonarrFiles.Load(key); ok && time.Since(v.(rememberedFiles).at) < sonarrFilesFor {
		return v.(rememberedFiles).files, nil
	}
	files := map[[2]int]string{}
	if err := e.sonarrEpisodeFiles(ctx, s, files); err != nil {
		return nil, err
	}
	e.sonarrFiles.Store(key, rememberedFiles{at: time.Now(), files: files})
	return files, nil
}

// sonarrEpisodeFiles fills in, for one series, the file Sonarr holds for each
// episode that has one.
func (e *Engine) sonarrEpisodeFiles(ctx context.Context, s store.ArrItem, into map[[2]int]string) error {
	a, err := e.arr(s.Instance)
	if err != nil {
		return err
	}
	q := url.Values{"seriesId": {strconv.FormatInt(s.ArrID, 10)}}
	var eps []struct {
		Season  int   `json:"seasonNumber"`
		Episode int   `json:"episodeNumber"`
		HasFile bool  `json:"hasFile"`
		FileID  int64 `json:"episodeFileId"`
	}
	if err := a.do(ctx, http.MethodGet, "/episode", q, nil, &eps); err != nil {
		return err
	}
	var files []struct {
		ID   int64  `json:"id"`
		Path string `json:"path"`
	}
	if err := a.do(ctx, http.MethodGet, "/episodefile", q, nil, &files); err != nil {
		return err
	}
	paths := map[int64]string{}
	for _, f := range files {
		paths[f.ID] = f.Path
	}
	for _, ep := range eps {
		if ep.HasFile && ep.FileID != 0 && paths[ep.FileID] != "" {
			into[[2]int{ep.Season, ep.Episode}] = paths[ep.FileID]
		}
	}
	return nil
}

// showKey compares show names loosely: case, a trailing (year) and
// punctuation don't matter.
func showKey(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if i := strings.LastIndex(t, " ("); i > 0 && strings.HasSuffix(t, ")") {
		t = t[:i]
	}
	var b strings.Builder
	for _, r := range t {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sameFileName(a, b string) bool {
	base := func(p string) string {
		p = strings.ReplaceAll(p, "\\", "/")
		return strings.ToLower(p[strings.LastIndex(p, "/")+1:])
	}
	return base(a) == base(b)
}

func inList(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

// recordingPlaying reports whether a recording's episode is on screen.
func recordingPlaying(playing []store.PlayingEpisode, show string, season, episode int, guid string) bool {
	for _, p := range playing {
		if p.Holds(show, season, episode, guid) {
			return true
		}
	}
	return false
}

// dvrCandidates lists watched recordings that may be deleted from Plex.
func (e *Engine) dvrCandidates(ctx context.Context) ([]DeleteCandidate, []DeleteSkip, []string) {
	rules := e.DVRRules(ctx)
	if e.plex == nil || len(rules.Libraries) == 0 || len(rules.Users) == 0 || (!rules.Whole && len(rules.Shows) == 0) {
		return nil, nil, nil
	}
	users, err := e.PlexUsers(ctx)
	if err != nil {
		return nil, nil, []string{"Plex couldn't be reached, so DVR recordings were skipped"}
	}
	clients := map[string]*plex.Client{}
	for _, u := range users {
		clients[strings.ToLower(u.Name)] = u.Client
	}
	for _, name := range rules.Users {
		if clients[strings.ToLower(name)] == nil {
			return nil, nil, []string{name + " isn't a Plex user here, so DVR recordings can't be confirmed as watched and were skipped"}
		}
	}
	// Only shows that have .ts recordings: reading every show in a library
	// from Plex, as "every show" used to, took minutes on a large library and
	// listed thousands of ordinary episodes that could never be deleted here.
	shows, err := e.st.PlexShowNamesIn(ctx, rules.Libraries)
	if err != nil {
		return nil, nil, []string{"The Plex archive couldn't be read, so DVR recordings were skipped"}
	}
	// Shows are chosen by Plex's id for them, and by name. Plex gives a show a
	// new id when every recording of it was deleted and a new one arrives, so
	// the name keeps the choice working after that.
	chosen, err := e.st.PlexShowTitles(ctx, rules.Shows)
	if err != nil {
		return nil, nil, []string{"The Plex archive couldn't be read, so DVR recordings were skipped"}
	}
	sonarr, err := e.st.SonarrFolders(ctx)
	if err != nil {
		return nil, nil, []string{"Sonarr's folders couldn't be read, so DVR recordings were skipped"}
	}
	cutoff := time.Now().Add(-time.Duration(rules.GraceMinutes) * time.Minute).Unix()
	var picked []store.PlexEntry
	for _, sh := range shows {
		if rules.Whole || inList(rules.Shows, sh.RatingKey) || chosen[strings.ToLower(sh.Title)] {
			picked = append(picked, sh)
		}
	}
	// Each show asks Plex for its episodes as each person, which is most of
	// the time this takes, so a few shows are read at once. The answers are
	// put together in the shows' order, so the page reads the same.
	type showResult struct {
		out      []DeleteCandidate
		skipped  []DeleteSkip
		problems []string
	}
	// Only the episode on screen is held back, not its whole show.
	playing, err := e.st.PlayingEpisodes(ctx)
	if err != nil {
		return nil, nil, []string{"What is playing now couldn't be read, so DVR recordings were skipped"}
	}
	results := make([]showResult, len(picked))
	eachAtOnce(len(picked), func(i int) {
		sh, res := picked[i], &results[i]
		out, skipped, problems := &res.out, &res.skipped, &res.problems
		// Plex's watched state, per person.
		seen := map[string]map[string]bool{}
		var leaves []*plex.LibItem
		failed, gone := false, false
		for _, name := range rules.Users {
			got, err := clients[strings.ToLower(name)].Leaves(ctx, sh.RatingKey)
			if errors.Is(err, plex.ErrNotFound) {
				gone = true // deleted from Plex since the last archive: nothing left to delete
				break
			}
			if err != nil {
				failed = true
				e.log.Warn("auto-delete: couldn't read a DVR show from Plex", "show", sh.Title, "as", name, "err", err)
				break
			}
			seen[name] = map[string]bool{}
			for _, l := range got {
				if l.ViewCount > 0 {
					seen[name][l.RatingKey] = true
				}
			}
			if leaves == nil {
				leaves = got
			}
		}
		if gone {
			return
		}
		if failed {
			*problems = append(*problems, sh.Title+": couldn't read it from Plex")
			return
		}
		// Watching Sonarr's copy of an episode counts as watching the
		// recording: Plex marks only the copy that was played. The other
		// copies are looked up once per show, and only if needed.
		var other map[string]map[string]bool // person -> guid -> another copy watched
		otherWatched := func(name, guid string) bool {
			if other == nil {
				other = e.otherCopiesWatched(ctx, leaves, rules.Users, clients)
			}
			return other[name][guid]
		}
		for _, l := range leaves {
			// A listing may leave the library name out; the final check before a
			// delete reads the item itself and insists on it.
			if l.Type != "episode" || (l.LibrarySectionTitle != "" && !inList(rules.Libraries, l.LibrarySectionTitle)) {
				continue
			}
			if !strings.HasSuffix(strings.ToLower(l.File()), ".ts") {
				continue // not a recording: nothing to check and nothing to say
			}
			item := fmt.Sprintf("S%02dE%02d", l.ParentIndex, l.Index)
			here, err := e.st.WatchedByGuid(ctx, l.GUID)
			if err != nil {
				continue
			}
			last, ok := allWatched(rules.Users, here, cutoff)
			if !ok {
				continue // not watched here by everyone yet: nothing to report
			}
			if recordingPlaying(playing, sh.Title, l.ParentIndex, l.Index, l.GUID) {
				*skipped = append(*skipped, DeleteSkip{sh.Title, item, stillPlaying})
				continue
			}
			plexAgrees := true
			for _, name := range rules.Users {
				if !seen[name][l.RatingKey] && !otherWatched(name, l.GUID) {
					*skipped = append(*skipped, DeleteSkip{sh.Title, item, "Watched here, but Plex doesn't show it as watched by " + name})
					plexAgrees = false
					break
				}
			}
			if !plexAgrees {
				continue
			}
			if !strings.HasSuffix(strings.ToLower(l.File()), ".ts") {
				continue // not a recording at all: nothing to say about it
			}
			if len(l.Files()) > 1 {
				*skipped = append(*skipped, DeleteSkip{sh.Title, item, "Not deleted: " + sharedEntry})
				continue
			}
			if why := dvrFileProblem(l.File(), sonarr); why != "" {
				*skipped = append(*skipped, DeleteSkip{sh.Title, item, "Not deleted: " + why})
				continue
			}
			*out = append(*out, DeleteCandidate{Instance: "Plex DVR: " + sh.Section, Kind: "recording", Title: sh.Title, Item: item,
				Users: rules.Users, LastWatch: last, Key: "plex|" + l.RatingKey, Path: l.File(), FromPlex: true, PlexKey: l.RatingKey})
		}
	})
	var out []DeleteCandidate
	var skipped []DeleteSkip
	var problems []string
	for _, res := range results {
		out = append(out, res.out...)
		skipped = append(skipped, res.skipped...)
		problems = append(problems, res.problems...)
	}
	return out, skipped, problems
}

// eachAtOnce runs work(0) to work(n-1), previewAtOnce at a time, and waits
// for them all. Each call writes only its own slot of the caller's results.
func eachAtOnce(n int, work func(i int)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, previewAtOnce)
	for i := 0; i < n; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			work(i)
		}(i)
	}
	wg.Wait()
}

// dvrFileProblem says why a file must not be deleted as a DVR recording, or
// "" if it may. Plex DVR records to .ts files; anything else came from
// somewhere else. A file inside a folder that a Sonarr series uses is
// Sonarr's, whatever its type: Sonarr deletes those, not this.
func dvrFileProblem(path string, sonarr map[string]bool) string {
	if path == "" {
		return "Plex doesn't say which file it is"
	}
	if !strings.HasSuffix(strings.ToLower(path), ".ts") {
		return "not a .ts recording, so it isn't treated as DVR"
	}
	parts := strings.Split(strings.ReplaceAll(path, "\\", "/"), "/")
	for _, dir := range parts[:len(parts)-1] {
		if dir != "" && sonarr[strings.ToLower(dir)] {
			return "it is in a folder Sonarr uses (" + dir + "), so it is Sonarr's file, not a recording"
		}
	}
	return ""
}

// watchedOtherCopy says whether, for this Plex user, another copy of the
// same episode (by Plex guid), such as Sonarr's file in another library, is
// marked watched in Plex.
func (e *Engine) watchedOtherCopy(ctx context.Context, c *plex.Client, guid, except string) bool {
	if c == nil {
		return false
	}
	keys, err := e.st.PlexKeysByGuid(ctx, guid, except)
	if err != nil || len(keys) == 0 {
		return false
	}
	raws, err := c.MetadataRaw(ctx, keys)
	if err != nil {
		return false
	}
	for _, raw := range raws {
		if it, err := plex.ParseLibItem(raw); err == nil && it.ViewCount > 0 {
			return true
		}
	}
	return false
}

// otherCopiesWatched finds, for a show's episodes, which have another copy
// (same Plex guid, e.g. Sonarr's file) that each person has watched: one
// database lookup, then Plex is asked about up to 50 copies at a time.
func (e *Engine) otherCopiesWatched(ctx context.Context, leaves []*plex.LibItem, users []string, clients map[string]*plex.Client) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	mine := map[string]bool{}
	var guids []string
	for _, l := range leaves {
		mine[l.RatingKey] = true
		if l.GUID != "" {
			guids = append(guids, l.GUID)
		}
	}
	byGuid, err := e.st.PlexKeysByGuids(ctx, guids)
	if err != nil {
		return out
	}
	guidOf := map[string]string{}
	var keys []string
	for g, ks := range byGuid {
		for _, k := range ks {
			if !mine[k] {
				guidOf[k] = g
				keys = append(keys, k)
			}
		}
	}
	for _, name := range users {
		out[name] = map[string]bool{}
		c := clients[strings.ToLower(name)]
		if c == nil {
			continue
		}
		for start := 0; start < len(keys); start += 50 {
			raws, err := c.MetadataRaw(ctx, keys[start:min(start+50, len(keys))])
			if err != nil {
				break
			}
			for _, raw := range raws {
				if it, err := plex.ParseLibItem(raw); err == nil && it.ViewCount > 0 {
					out[name][guidOf[it.RatingKey]] = true
				}
			}
		}
	}
	return out
}

// errNoLongerReady: Sonarr no longer has its own copy of a replaced
// recording, so it isn't deleted. Not a failure, not reported.
var errNoLongerReady = errors.New("Sonarr no longer has its own copy")

// errShowNotFinished: a whole show that stopped being finished and fully
// watched between the preview and the delete.
var errShowNotFinished = errors.New("the show is no longer finished and fully watched")

// sonarrStillHasCopy asks Sonarr, fresh, whether it still has its own file
// for the recording's episode, other than the recording itself.
func (e *Engine) sonarrStillHasCopy(ctx context.Context, s store.ArrItem, it *plex.LibItem) bool {
	files := map[[2]int]string{}
	if err := e.sonarrEpisodeFiles(ctx, s, files); err != nil {
		return false
	}
	e.sonarrFiles.Store(s.Instance+"|"+strconv.FormatInt(s.ArrID, 10), rememberedFiles{at: time.Now(), files: files})
	theirs, ok := files[[2]int{it.ParentIndex, it.Index}]
	return ok && !sameFileName(theirs, it.File())
}

// sharedEntry: Plex keeps the recording in one entry with another file, and
// deleting the entry deletes every file in it, so it is left alone.
const sharedEntry = "Plex keeps this recording together with another file, so deleting it would delete both"

// errAlreadyGone: Plex no longer has the recording, so there is nothing to
// delete. It is not a failure and is not reported.
var errAlreadyGone = errors.New("already gone from Plex")

// deleteRecording reads the item one more time and deletes it only if it is
// still the same episode, in a DVR library, with the same file, and watched.
func (e *Engine) deleteRecording(ctx context.Context, c DeleteCandidate) error {
	if e.plex == nil || c.PlexKey == "" {
		return errors.New("Plex isn't connected")
	}
	rules := e.DVRRules(ctx)
	raws, err := e.plex.MetadataRaw(ctx, []string{c.PlexKey})
	if errors.Is(err, plex.ErrNotFound) || (err == nil && len(raws) == 0) {
		_ = e.st.MarkPlexItemGone(ctx, c.PlexKey)
		return errAlreadyGone
	}
	if err != nil {
		return err
	}
	if len(raws) != 1 {
		return errors.New("it is no longer in Plex")
	}
	it, err := plex.ParseLibItem(raws[0])
	if err != nil {
		return err
	}
	switch {
	case it.RatingKey != c.PlexKey || it.Type != "episode":
		return errors.New("Plex now has something else under that id")
	case !strings.EqualFold(it.GrandparentTitle, c.Title) || fmt.Sprintf("S%02dE%02d", it.ParentIndex, it.Index) != c.Item:
		return errors.New("it is no longer the same episode")
	case !inList(rules.Libraries, it.LibrarySectionTitle):
		return errors.New("it is no longer in a DVR library")
	case it.File() != c.Path:
		return errors.New("its file changed")
	case len(it.Files()) != 1: // deleting the entry would delete the other file too
		return errors.New(sharedEntry)
	case it.ViewCount == 0 && !e.watchedOtherCopy(ctx, e.plex, it.GUID, it.RatingKey): // never an unwatched recording, even one Sonarr has
		return errors.New("Plex no longer shows it as watched")
	case c.Replaced && c.series != nil && !e.sonarrStillHasCopy(ctx, *c.series, it):
		return errNoLongerReady
	}
	sonarr, err := e.st.SonarrFolders(ctx)
	if err != nil {
		return err
	}
	if why := dvrFileProblem(it.File(), sonarr); why != "" {
		return errors.New(why)
	}
	if err := e.plex.DeleteRecording(ctx, c.PlexKey); err != nil {
		if errors.Is(err, plex.ErrUnauthorized) || strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "403") {
			return errors.New("Plex refused. Turn on Allow media deletion in Plex under Settings, Library")
		}
		return err
	}
	return nil
}
