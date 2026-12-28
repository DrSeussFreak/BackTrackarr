package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Auto-delete removes a file through the Sonarr, Radarr or Whisparr that owns
// it, only after every user assigned to that title has watched it. Nothing is
// deleted unless the master switch and that title's rule are both on.
//
// A title gets a rule on the Auto-delete page, or by carrying a tag (by
// default "autodelete") in Sonarr or Radarr. Recordings in a Plex library
// marked as DVR are deleted from Plex itself: see autodelete_dvr.go.
//
// Three things stand between a rule and a delete:
//   - the plays recorded here, matched by id, for every assigned person;
//   - Plex's own watched state for each of them, when Plex is connected;
//   - a waiting time, during which the file is listed and can be kept.
//
// Just before deleting, the file is read again and must still be the same
// one. Every delete, and every failure, is logged.

const (
	deleteMasterKey = "autodelete|enabled"
	deleteScopeKey  = "autodelete|scope"
	deleteMaxPerRun = 25 // a wrong rule can only do limited damage in one run

	deleteOptionsKey   = "autodelete|options"
	defaultDeleteTag   = "autodelete"
	defaultDelayHours  = 0 // the old shared wait; each title's own wait replaced it
	defaultWaitMinutes = 60
)

// After a watch, the check waits this long so Plex has marked it watched too
// and a burst of plays is handled in one go.
var deleteSoonAfter = 90 * time.Second

// DeleteOptions are the settings shared by every rule.
type DeleteOptions struct {
	DelayHours int      `json:"delay_hours"` // the old shared wait, folded into each title's own (foldSharedWait)
	Tag        string   `json:"tag"`         // the Sonarr/Radarr tag that opts a title in
	TagUsers   []string `json:"tag_users"`   // who must watch a tagged title
	// WaitMinutes is the wait a title starts with when it is first ticked,
	// and the wait for tagged titles. 0 deletes as soon as it has been watched.
	WaitMinutes *int `json:"wait_minutes,omitempty"`
	// WaitHours and WaitDays are how that was saved before waits were in minutes.
	WaitHours *int `json:"wait_hours,omitempty"`
	WaitDays  *int `json:"wait_days,omitempty"`
	// KeepInPlaylists holds back anything in a video playlist someone made.
	KeepInPlaylists bool `json:"keep_in_playlists,omitempty"`
}

// NewWaitMinutes is the wait, in minutes, for titles that don't have their own yet.
func (o DeleteOptions) NewWaitMinutes() int {
	switch {
	case o.WaitMinutes != nil && *o.WaitMinutes >= 0:
		return *o.WaitMinutes
	case o.WaitHours != nil && *o.WaitHours >= 0:
		return *o.WaitHours * 60
	case o.WaitDays != nil && *o.WaitDays >= 0:
		return *o.WaitDays * 24 * 60
	}
	return defaultWaitMinutes
}

// SetNewWaitMinutes saves the wait for newly ticked titles, in minutes.
func (o *DeleteOptions) SetNewWaitMinutes(n int) {
	o.WaitMinutes, o.WaitHours, o.WaitDays = &n, nil, nil
}

// AutoDeleteOptions returns the saved options, with defaults filled in.
func (e *Engine) AutoDeleteOptions(ctx context.Context) DeleteOptions {
	o := DeleteOptions{DelayHours: defaultDelayHours, Tag: defaultDeleteTag}
	if v, _ := e.st.GetKV(ctx, deleteOptionsKey); v != "" {
		_ = json.Unmarshal([]byte(v), &o)
	}
	o.Tag = strings.TrimSpace(o.Tag)
	if o.DelayHours < 0 {
		o.DelayHours = 0
	}
	return o
}

func (e *Engine) SetAutoDeleteOptions(ctx context.Context, o DeleteOptions) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return e.st.SetKV(ctx, deleteOptionsKey, string(b))
}

// previewAtOnce is how many titles the preview checks at the same time.
// Each check talks to Sonarr or Radarr and Plex; a few at once keeps those
// servers and the database connections comfortable.
const previewAtOnce = 4

// DeleteSkip is a file that met its rule here but won't be deleted, and why.
type DeleteSkip struct {
	Title, Item, Why string
}

// DeletePreview is everything the Auto-delete page shows about what is ready.
type DeletePreview struct {
	Ready []DeleteCandidate
	// Waiting is files everyone has watched that are still inside their
	// title's wait. Only Delete now touches them; the scheduled run doesn't.
	Waiting []DeleteCandidate
	Skipped []DeleteSkip
	// NoLibrary is titles with a rule that a library filter can't place yet:
	// no play of theirs is linked to Plex. They are checked once one is.
	NoLibrary []string
	// Newest is watched files that stay because they are among a show's
	// newest episodes.
	Newest   []DeleteSkip
	Problems []string
	Kept     []store.PendingDelete
}

// DeleteScope limits auto-delete to chosen servers and libraries. Mode is
// all, include or exclude.
type DeleteScope struct {
	ServerMode  string   `json:"server_mode"`
	Servers     []string `json:"servers"`
	LibraryMode string   `json:"library_mode"`
	Libraries   []string `json:"libraries"`
}

func scopeAllows(mode string, list []string, vals []string) bool {
	if mode != "include" && mode != "exclude" {
		return true
	}
	hit := false
	for _, v := range vals {
		for _, l := range list {
			if strings.EqualFold(v, l) {
				hit = true
			}
		}
	}
	if mode == "exclude" {
		// A title whose library is unknown can't be proven outside the list.
		return !hit && len(vals) > 0
	}
	return hit
}

// AutoDeleteOn reports the master switch, which is off until turned on.
func (e *Engine) AutoDeleteOn(ctx context.Context) bool {
	v, _ := e.st.GetKV(ctx, deleteMasterKey)
	return v == "1"
}

// SetAutoDelete turns the master switch on or off.
func (e *Engine) SetAutoDelete(ctx context.Context, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	return e.st.SetKV(ctx, deleteMasterKey, v)
}

// AutoDeleteScope returns the saved server and library scope.
func (e *Engine) AutoDeleteScope(ctx context.Context) DeleteScope {
	var sc DeleteScope
	if v, _ := e.st.GetKV(ctx, deleteScopeKey); v != "" {
		_ = json.Unmarshal([]byte(v), &sc)
	}
	if sc.ServerMode == "" {
		sc.ServerMode = "all"
	}
	if sc.LibraryMode == "" {
		sc.LibraryMode = "all"
	}
	return sc
}

// SetAutoDeleteScope saves the server and library scope.
func (e *Engine) SetAutoDeleteScope(ctx context.Context, sc DeleteScope) error {
	b, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	return e.st.SetKV(ctx, deleteScopeKey, string(b))
}

// DeleteCandidate is one file that has met its rule.
type DeleteCandidate struct {
	Instance   string
	Kind       string
	ArrID      int64
	Title      string
	Item       string // S01E02, or the movie's title
	FileID     int64
	EpisodeIDs []int64
	Users      []string
	LastWatch  int64

	Key       string // identifies the file on the waiting list
	Path      string // the file, to confirm it is still the same one
	FromPlex  bool   // a DVR recording, deleted from Plex itself
	PlexKey   string
	Tagged    bool
	Replaced  bool   // a watched DVR recording of an episode Sonarr now has
	Note      string // why it goes, when that isn't "everyone watched it"
	Scheduled bool   // on the waiting list
	DueAt     int64  // when it will be deleted
	Whole     bool   // the whole show, removed from Sonarr with its files
	eps       [][2]int
	series    *store.ArrItem    // for a replaced recording: the Sonarr series to ask again just before deleting
	rule      *store.DeleteRule // for a whole show: its rule, checked again just before deleting
}

func allWatched(users []string, got map[string]int64, cutoff int64) (int64, bool) {
	var last int64
	for _, u := range users {
		at, ok := got[strings.ToLower(u)]
		if !ok || at > cutoff {
			return 0, false
		}
		last = max(last, at)
	}
	return last, len(users) > 0
}

// tagRules returns the titles opted in by their tag in an instance.
func (e *Engine) tagRules(ctx context.Context, a arrClient, opts DeleteOptions) ([]store.DeleteRule, error) {
	if opts.Tag == "" {
		return nil, nil
	}
	var tags []struct {
		ID    int    `json:"id"`
		Label string `json:"label"`
	}
	if err := a.do(ctx, http.MethodGet, "/tag", nil, nil, &tags); err != nil {
		return nil, err
	}
	ids := map[int]bool{}
	for _, t := range tags {
		if strings.EqualFold(t.Label, opts.Tag) {
			ids[t.ID] = true
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	tagged, err := e.st.ArrTagged(ctx, a.inst.Name, ids)
	if err != nil {
		return nil, err
	}
	who := opts.TagUsers
	if len(who) == 0 {
		who = []string{e.defaultUser(ctx)}
	}
	out := tagged[:0]
	for _, r := range tagged {
		if r.Enabled && len(r.Users) > 0 {
			continue // it has its own rule, which is already counted
		}
		if len(r.Users) == 0 {
			r.Users = who
			r.GraceMinutes = opts.NewWaitMinutes() // no rule of its own, so no wait of its own
		}
		r.Enabled = true
		r.WholeSeries = false // a tag is about watched files; the whole show is the title's own choice
		out = append(out, r)
	}
	return out, nil
}

// PreviewAutoDelete lists what would be deleted now. It changes nothing.
func (e *Engine) PreviewAutoDelete(ctx context.Context) ([]DeleteCandidate, []string, error) {
	p, err := e.PreviewDeletes(ctx)
	if err != nil {
		return nil, nil, err
	}
	return p.Ready, p.Problems, nil
}

// PreviewDeletes works out what has met its rule and passed every check,
// what was held back and why, and what is being kept. It changes nothing.
func (e *Engine) PreviewDeletes(ctx context.Context) (*DeletePreview, error) {
	rules, err := e.st.ActiveDeleteRules(ctx)
	if err != nil {
		return nil, err
	}
	scope := e.AutoDeleteScope(ctx)
	opts := e.AutoDeleteOptions(ctx)
	prev := &DeletePreview{}
	// DVR recordings, and recordings Sonarr now has its own copy of, ask Plex
	// and Sonarr about things no title rule touches, so they are worked out
	// alongside the titles rather than after them. Their answers are added
	// in the same place as before, so the page reads the same.
	var (
		dvr, replaced                []DeleteCandidate
		dvrSkipped                   []DeleteSkip
		dvrProblems, replaceProblems []string
		sideWork                     sync.WaitGroup
	)
	// How long each part took, logged when the whole preview is slow.
	started := time.Now()
	var dvrTook, replacedTook, titlesTook time.Duration
	defer func() {
		if took := time.Since(started); took > 5*time.Second {
			e.log.Warn("auto-delete preview was slow", "took", took.Round(time.Millisecond).String(),
				"titles", titlesTook.Round(time.Millisecond).String(), "dvr", dvrTook.Round(time.Millisecond).String(),
				"replaced", replacedTook.Round(time.Millisecond).String(), "rules", len(rules))
		}
	}()
	sideWork.Add(2)
	go func() {
		defer sideWork.Done()
		t := time.Now()
		dvr, dvrSkipped, dvrProblems = e.dvrCandidates(ctx)
		dvrTook = time.Since(t)
	}()
	go func() {
		defer sideWork.Done()
		t := time.Now()
		replaced, replaceProblems = e.replacedRecordings(ctx)
		replacedTook = time.Since(t)
	}()
	// Each instance's tags are read at once; problems keep the instances' order.
	type tagResult struct {
		rules []store.DeleteRule
		err   error
	}
	tagged := make([]tagResult, len(e.cfg.Arr))
	var tagWork sync.WaitGroup
	for i, in := range e.cfg.Arr {
		tagWork.Add(1)
		go func(i int, in config.ArrInstance) {
			defer tagWork.Done()
			tagged[i].rules, tagged[i].err = e.tagRules(ctx, arrClient{in}, opts)
		}(i, in)
	}
	tagWork.Wait()
	for i, in := range e.cfg.Arr {
		if tagged[i].err != nil {
			prev.Problems = append(prev.Problems, "Couldn't read tags from "+in.Name+", so its tagged titles were skipped")
			continue
		}
		rules = append(rules, tagged[i].rules...)
	}
	// Each title asks Sonarr or Radarr and Plex about its files, which is
	// most of the time this takes, so a few titles are checked at once. The
	// answers are put together in the rules' order, so the page reads the
	// same every time.
	type ruleResult struct {
		ready, waiting []DeleteCandidate
		skipped        []DeleteSkip
		newest         []DeleteSkip
		noLibrary      string
		problem        string
		err            error
	}
	check := func(r store.DeleteRule) (res ruleResult) {
		// A title with a rule that the scope rules out is listed with the
		// reason, so it doesn't look like auto-delete forgot it.
		if !scopeAllows(scope.ServerMode, scope.Servers, []string{r.Instance}) {
			res.skipped = []DeleteSkip{{r.Title, "", r.Instance + " isn't in the servers auto-delete covers (Master switch and scope, at the top)"}}
			return
		}
		if scope.LibraryMode == "include" || scope.LibraryMode == "exclude" {
			libs, err := e.st.TitleLibraries(ctx, r)
			if err != nil {
				res.err = err
				return
			}
			if !scopeAllows(scope.LibraryMode, scope.Libraries, libs) {
				if len(libs) == 0 {
					res.noLibrary = r.Title
					return
				}
				res.skipped = []DeleteSkip{{r.Title, "", "Its Plex library (" + strings.Join(libs, ", ") +
					") isn't in the libraries auto-delete covers (Master switch and scope, at the top)"}}
				return
			}
		}
		a, err := e.arr(r.Instance)
		if err != nil {
			res.problem = r.Title + ": " + r.Instance + " is no longer configured"
			return
		}
		// Only the episode on screen is held back, not its whole show: while
		// someone watches several in a row, each goes once its wait is over.
		var playing []store.PlayingEpisode
		if r.Kind == "series" {
			if playing, err = e.st.PlayingForRule(ctx, r); err != nil {
				res.err = err
				return
			}
		} else if busy, err := e.st.BeingWatched(ctx, r); err != nil {
			res.err = err
			return
		} else if busy {
			res.skipped = []DeleteSkip{{r.Title, "", stillPlaying}}
			return
		}
		// Everything watched is gathered, then split by the title's wait, so
		// the page can also show what is still waiting and let it go early.
		now := time.Now()
		cutoff := now.Add(-time.Duration(r.GraceMinutes) * time.Minute).Unix()
		var found, unsure []DeleteCandidate
		switch {
		case r.Kind != "series":
			found, err = e.movieCandidates(ctx, a, r, now.Unix())
		case r.Enabled: // a show set to go only as a whole keeps its watched files until then
			found, unsure, res.newest, err = e.seriesFiles(ctx, a, r, now.Unix())
		}
		if err != nil {
			res.problem = r.Title + ": couldn't read it from " + r.Instance
			return
		}
		for i := range found {
			found[i].Tagged = r.Tagged
			found[i].Key = fmt.Sprintf("arr|%s|%s|%d", r.Instance, r.Kind, found[i].FileID)
		}
		var notEnded *DeleteSkip
		if r.Kind == "series" && r.WholeSeries {
			whole, skip, err := e.wholeSeriesCandidate(ctx, a, r, now.Unix())
			if err != nil {
				res.problem = r.Title + ": couldn't read it from " + r.Instance
				return
			}
			notEnded = skip
			if whole != nil && len(playing) > 0 {
				// Anyone playing any of it holds the whole show.
				res.skipped = append(res.skipped, DeleteSkip{r.Title, WholeShowItem, stillPlaying})
			} else if whole != nil {
				found = append(found, *whole)
			}
		}
		found, held := holdPlaying(found, playing)
		if notEnded != nil {
			held = append(held, *notEnded)
		}
		ok, skipped := e.plexConfirms(ctx, r, found)
		// Files with no watch on record under their own number: Plex is
		// asked about each file itself. One on screen is left out quietly.
		unsure, _ = holdPlaying(unsure, playing)
		for _, c := range e.plexFileWatched(ctx, r, unsure) {
			c.Tagged = r.Tagged
			c.Key = fmt.Sprintf("arr|%s|%s|%d", r.Instance, r.Kind, c.FileID)
			ok = append(ok, c)
		}
		if opts.KeepInPlaylists && len(ok) > 0 {
			var listed []DeleteSkip
			ok, listed = e.holdListed(ctx, r, ok)
			skipped = append(skipped, listed...)
		}
		for _, c := range ok {
			if c.LastWatch > cutoff {
				c.DueAt = c.LastWatch + int64(r.GraceMinutes)*60
				res.waiting = append(res.waiting, c)
				continue
			}
			res.ready = append(res.ready, c)
		}
		res.skipped = append(res.skipped, append(held, skipped...)...)
		return
	}
	results := make([]ruleResult, len(rules))
	var wg sync.WaitGroup
	sem := make(chan struct{}, previewAtOnce)
	for i, r := range rules {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, r store.DeleteRule) {
			defer wg.Done()
			defer func() { <-sem }()
			results[i] = check(r)
		}(i, r)
	}
	wg.Wait()
	titlesTook = time.Since(started)
	sideWork.Wait()
	var out, waitingNow []DeleteCandidate
	for _, res := range results {
		if res.err != nil {
			return nil, res.err
		}
		out = append(out, res.ready...)
		waitingNow = append(waitingNow, res.waiting...)
		prev.Skipped = append(prev.Skipped, res.skipped...)
		sort.Slice(res.newest, func(i, j int) bool { return res.newest[i].Item < res.newest[j].Item })
		prev.Newest = append(prev.Newest, res.newest...)
		if res.noLibrary != "" {
			prev.NoLibrary = append(prev.NoLibrary, res.noLibrary)
		}
		if res.problem != "" {
			prev.Problems = append(prev.Problems, res.problem)
		}
	}
	skipped, problems := dvrSkipped, dvrProblems
	if opts.KeepInPlaylists && len(dvr)+len(replaced) > 0 {
		var a, b []DeleteSkip
		dvr, a = e.holdListed(ctx, store.DeleteRule{}, dvr)
		replaced, b = e.holdListed(ctx, store.DeleteRule{}, replaced)
		skipped = append(skipped, append(a, b...)...)
	}
	out = append(out, dvr...)
	seenKey := map[string]bool{}
	for _, c := range out {
		seenKey[c.Key] = true
	}
	for _, c := range replaced {
		if !seenKey[c.Key] {
			out = append(out, c)
		}
	}
	problems = append(problems, replaceProblems...)
	prev.Skipped = append(prev.Skipped, skipped...)
	prev.Problems = append(prev.Problems, problems...)

	pending, err := e.st.PendingDeletes(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range out {
		p, waiting := pending[c.Key]
		if waiting && p.Kept {
			continue
		}
		if waiting {
			c.Scheduled, c.DueAt = true, p.DueAt
		}
		prev.Ready = append(prev.Ready, c)
	}
	for _, c := range waitingNow {
		if p, ok := pending[c.Key]; ok && p.Kept {
			continue
		}
		prev.Waiting = append(prev.Waiting, c)
	}
	sort.SliceStable(prev.Waiting, func(i, j int) bool { return prev.Waiting[i].DueAt < prev.Waiting[j].DueAt })
	for _, p := range pending {
		if p.Kept {
			prev.Kept = append(prev.Kept, p)
		}
	}
	sort.Strings(prev.NoLibrary)
	sort.Slice(prev.Kept, func(i, j int) bool {
		return prev.Kept[i].Title+prev.Kept[i].Item < prev.Kept[j].Title+prev.Kept[j].Item
	})
	sort.SliceStable(prev.Ready, func(i, j int) bool { return prev.Ready[i].LastWatch < prev.Ready[j].LastWatch })
	return prev, nil
}

// plexConfirms is the second check: Plex itself must show each file as
// watched by every assigned person. With no Plex connected there is nothing
// to ask, and the plays recorded here stand alone.
func (e *Engine) plexConfirms(ctx context.Context, r store.DeleteRule, found []DeleteCandidate) ([]DeleteCandidate, []DeleteSkip) {
	if e.plex == nil || len(found) == 0 {
		return found, nil
	}
	skipAll := func(why string) ([]DeleteCandidate, []DeleteSkip) {
		var out []DeleteSkip
		for _, c := range found {
			out = append(out, DeleteSkip{c.Title, c.Item, why})
		}
		return nil, out
	}
	keys, err := e.st.PlexKeysForRule(ctx, r)
	if err != nil {
		return skipAll("Plex couldn't be checked")
	}
	for _, c := range found { // a file from the last minutes may not be in the copy yet
		if slices.ContainsFunc(c.eps, func(ep [2]int) bool { return len(keys[ep]) == 0 }) {
			typ := "show"
			if r.Kind == "movie" {
				typ = "movie"
			}
			if e.lookInPlex(ctx, typ, c.Title) {
				if again, err := e.st.PlexKeysForRule(ctx, r); err == nil {
					keys = again
				}
			}
			break
		}
	}
	users, err := e.PlexUsers(ctx)
	if err != nil {
		return skipAll("Plex couldn't be reached to double-check")
	}
	clients := map[string]*plex.Client{}
	for _, u := range users {
		clients[strings.ToLower(u.Name)] = u.Client
	}
	var all []string
	seen := map[string]bool{}
	for _, c := range found {
		for _, ep := range c.eps {
			for _, k := range keys[ep] {
				if !seen[k] {
					seen[k] = true
					all = append(all, k)
				}
			}
		}
	}
	// watched[user][rating key]
	watched := map[string]map[string]bool{}
	for _, name := range r.Users {
		c := clients[strings.ToLower(name)]
		if c == nil {
			return skipAll(name + " isn't a Plex user here, so Plex can't confirm they watched it")
		}
		got := map[string]bool{}
		for start := 0; start < len(all); start += 50 {
			raws, err := c.MetadataRaw(ctx, all[start:min(start+50, len(all))])
			if err != nil {
				return skipAll("Plex couldn't be reached to double-check")
			}
			for _, raw := range raws {
				if it, err := plex.ParseLibItem(raw); err == nil && it.ViewCount > 0 {
					got[it.RatingKey] = true
				}
			}
		}
		watched[name] = got
	}
	var ok []DeleteCandidate
	var skipped []DeleteSkip
next:
	for _, c := range found {
		for _, ep := range c.eps {
			if len(keys[ep]) == 0 {
				skipped = append(skipped, DeleteSkip{c.Title, c.Item, "Plex doesn't list it, so it can't be double-checked"})
				continue next
			}
			for _, name := range r.Users {
				yes := false
				for _, k := range keys[ep] {
					yes = yes || watched[name][k]
				}
				if !yes {
					skipped = append(skipped, DeleteSkip{c.Title, c.Item, "Watched here, but Plex doesn't show it as watched by " + name})
					continue next
				}
			}
		}
		ok = append(ok, c)
	}
	return ok, skipped
}

// stillPlaying is why an episode on screen is left alone for now.
const stillPlaying = "Someone is playing it right now, so it waits until they stop"

// holdPlaying takes out the files with an episode that is on screen. A double
// episode is one file, so either half playing holds it.
func holdPlaying(found []DeleteCandidate, playing []store.PlayingEpisode) ([]DeleteCandidate, []DeleteSkip) {
	if len(playing) == 0 {
		return found, nil
	}
	var free []DeleteCandidate
	var held []DeleteSkip
	for _, c := range found {
		busy := false
		for _, p := range playing {
			// These are all of this show, so only the numbers are compared.
			for _, ep := range c.eps {
				busy = busy || p.Holds(p.Show, ep[0], ep[1], "")
			}
		}
		if busy {
			held = append(held, DeleteSkip{c.Title, c.Item, stillPlaying})
			continue
		}
		free = append(free, c)
	}
	return free, held
}

func (e *Engine) seriesCandidates(ctx context.Context, a arrClient, r store.DeleteRule, cutoff int64) ([]DeleteCandidate, error) {
	found, _, _, err := e.seriesFiles(ctx, a, r, cutoff)
	return found, err
}

// seriesFiles is seriesCandidates plus the files whose episodes have no
// watch on record here under their number. Those may still have been
// watched (a play can be filed under another number when two sources number
// a season differently), so Plex is asked about the file itself.
func (e *Engine) seriesFiles(ctx context.Context, a arrClient, r store.DeleteRule, cutoff int64) (found, unsure []DeleteCandidate, newestKept []DeleteSkip, err error) {
	var eps []struct {
		ID            int64  `json:"id"`
		SeasonNumber  int    `json:"seasonNumber"`
		EpisodeNumber int    `json:"episodeNumber"`
		TVDB          int    `json:"tvdbId"`
		AirDateUTC    string `json:"airDateUtc"`
		EpisodeFileID int64  `json:"episodeFileId"`
		HasFile       bool   `json:"hasFile"`
	}
	if err := a.do(ctx, http.MethodGet, "/episode", url.Values{"seriesId": {strconv.FormatInt(r.ArrID, 10)}}, nil, &eps); err != nil {
		return nil, nil, nil, err
	}
	specials := map[int]store.Special{}
	for _, ep := range eps {
		if ep.SeasonNumber == 0 {
			specials[ep.EpisodeNumber] = store.Special{TVDB: ep.TVDB, Aired: ep.AirDateUTC}
		}
	}
	watches, err := e.st.EpisodeWatches(ctx, r, specials)
	if err != nil {
		return nil, nil, nil, err
	}
	// The file paths are for the "is it still the same file" check. An
	// instance that can't list them just goes without it.
	var fileList []struct {
		ID   int64  `json:"id"`
		Path string `json:"path"`
	}
	paths := map[int64]string{}
	if err := a.do(ctx, http.MethodGet, "/episodefile", url.Values{"seriesId": {strconv.FormatInt(r.ArrID, 10)}}, nil, &fileList); err == nil {
		for _, f := range fileList {
			paths[f.ID] = f.Path
		}
	}
	type group struct {
		ids    []int64
		labels []string
		eps    [][2]int
		last   int64
		ok     bool
	}
	files := map[int64]*group{}
	newest := map[int64]airing{} // each file's newest episode, for KeepLast
	dated := make([]arrAired, 0, len(eps))
	for _, ep := range eps {
		dated = append(dated, arrAired{ep.ID, ep.SeasonNumber, ep.EpisodeNumber, ep.AirDateUTC})
	}
	aired := airings(dated)
	for _, ep := range eps {
		if !ep.HasFile || ep.EpisodeFileID == 0 {
			continue
		}
		g := files[ep.EpisodeFileID]
		if g == nil {
			g = &group{ok: true}
			files[ep.EpisodeFileID] = g
		}
		if at, ok := aired[ep.ID]; ok {
			if n, have := newest[ep.EpisodeFileID]; !have || at.after(n) {
				newest[ep.EpisodeFileID] = at
			}
		}
		// A double episode is one file, so everyone must have seen both.
		last, ok := allWatched(r.Users, watches[[2]int{ep.SeasonNumber, ep.EpisodeNumber}], cutoff)
		g.ok = g.ok && ok
		g.last = max(g.last, last)
		g.ids = append(g.ids, ep.ID)
		g.eps = append(g.eps, [2]int{ep.SeasonNumber, ep.EpisodeNumber})
		g.labels = append(g.labels, fmt.Sprintf("S%02dE%02d", ep.SeasonNumber, ep.EpisodeNumber))
	}
	stays := newestFiles(newest, r.KeepLast)
	for id, g := range files {
		if stays[id] { // one of the newest episodes this show always keeps
			if g.ok {
				newestKept = append(newestKept, DeleteSkip{r.Title, strings.Join(g.labels, "+"), "Watched, but one of the newest " + strconv.Itoa(r.KeepLast) + " this show always keeps"})
			}
			continue
		}
		c := DeleteCandidate{Instance: r.Instance, Kind: "series", ArrID: r.ArrID, Title: r.Title,
			Item: strings.Join(g.labels, "+"), FileID: id, EpisodeIDs: g.ids, Users: r.Users, LastWatch: g.last, Path: paths[id], eps: g.eps}
		if g.ok {
			found = append(found, c)
		} else if c.Path != "" {
			c.LastWatch = 0
			unsure = append(unsure, c)
		}
	}
	return found, unsure, newestKept, nil
}

// watchedByFile is the note on a file deleted on Plex's word about the file
// itself.
const watchedByFile = "Plex shows this exact file as watched; its play here is filed under another episode number"

// plexFileWatched keeps the files Plex itself shows as watched by everyone
// the rule names, matched by file name, not by episode number. It is the
// strongest evidence there is, and anything short of it (Plex not connected
// or not answering, a person Plex doesn't know, no such file in Plex)
// confirms nothing.
func (e *Engine) plexFileWatched(ctx context.Context, r store.DeleteRule, unsure []DeleteCandidate) []DeleteCandidate {
	if e.plex == nil || len(unsure) == 0 || len(r.Users) == 0 {
		return nil
	}
	byEp, err := e.st.PlexKeysForRule(ctx, r)
	if err != nil {
		return nil
	}
	var keys []string
	seen := map[string]bool{}
	for _, ks := range byEp {
		for _, k := range ks {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	users, err := e.PlexUsers(ctx)
	if err != nil {
		return nil
	}
	clients := map[string]*plex.Client{}
	for _, u := range users {
		clients[strings.ToLower(u.Name)] = u.Client
	}
	// file name -> the latest time each person finished it, per Plex
	fileOf := map[string]string{} // rating key -> file name, as the first person who can see it reports
	watched := map[string]map[string]int64{}
	for _, name := range r.Users {
		c := clients[strings.ToLower(name)]
		if c == nil {
			return nil
		}
		got := map[string]int64{}
		for start := 0; start < len(keys); start += 50 {
			raws, err := c.MetadataRaw(ctx, keys[start:min(start+50, len(keys))])
			if err != nil {
				return nil
			}
			for _, raw := range raws {
				it, err := plex.ParseLibItem(raw)
				if err != nil {
					continue
				}
				for _, m := range it.Media {
					for _, part := range m.Part {
						if part.File != "" {
							fileOf[it.RatingKey] = fileName(part.File)
						}
					}
				}
				if it.ViewCount > 0 {
					got[it.RatingKey] = max(it.LastViewedAt, 1)
				}
			}
		}
		watched[name] = got
	}
	var out []DeleteCandidate
next:
	for _, c := range unsure {
		want := fileName(c.Path)
		var last int64
		for _, name := range r.Users {
			at := int64(0)
			for key, f := range fileOf {
				if f == want {
					at = max(at, watched[name][key])
				}
			}
			if at == 0 {
				continue next
			}
			last = max(last, at)
		}
		c.LastWatch, c.Note = last, watchedByFile
		out = append(out, c)
	}
	return out
}

// fileName is the last part of a path, whichever way its slashes lean: the
// same file has one path in Sonarr and another in Plex.
func fileName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return strings.ToLower(p)
}

func (e *Engine) movieCandidates(ctx context.Context, a arrClient, r store.DeleteRule, cutoff int64) ([]DeleteCandidate, error) {
	var mv struct {
		HasFile   bool `json:"hasFile"`
		MovieFile *struct {
			ID   int64  `json:"id"`
			Path string `json:"path"`
		} `json:"movieFile"`
	}
	if err := a.do(ctx, http.MethodGet, "/movie/"+strconv.FormatInt(r.ArrID, 10), nil, nil, &mv); err != nil {
		return nil, err
	}
	if !mv.HasFile || mv.MovieFile == nil || mv.MovieFile.ID == 0 {
		return nil, nil
	}
	watches, err := e.st.MovieWatches(ctx, r)
	if err != nil {
		return nil, err
	}
	last, ok := allWatched(r.Users, watches, cutoff)
	if !ok {
		return nil, nil
	}
	return []DeleteCandidate{{Instance: r.Instance, Kind: "movie", ArrID: r.ArrID, Title: r.Title, Item: r.Title,
		FileID: mv.MovieFile.ID, Users: r.Users, LastWatch: last, Path: mv.MovieFile.Path, eps: [][2]int{{0, 0}}}}, nil
}

// RunAutoDeleteOnce puts newly ready files on the waiting list and deletes
// the ones whose wait is over, if the master switch is on.
func (e *Engine) RunAutoDeleteOnce(ctx context.Context, report func(string)) error {
	if !e.AutoDeleteOn(ctx) {
		report("auto-delete is off, so nothing was deleted")
		return nil
	}
	prev, err := e.PreviewDeletes(ctx)
	if err != nil {
		return err
	}
	pending, err := e.st.PendingDeletes(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	delay := time.Duration(e.AutoDeleteOptions(ctx).DelayHours) * time.Hour
	deleted, scheduled, waiting := 0, 0, 0
	var nextDue int64 // when the soonest waiting file's turn comes
	var failed []string
	ready := map[string]bool{}
	gone := map[string]bool{} // shows removed as a whole in this run: their files went with them
	for _, c := range prev.Ready {
		ready[c.Key] = true
		if gone[showOf(c)] {
			_ = e.st.DropPendingDelete(ctx, c.Key)
			continue
		}
		p, known := pending[c.Key]
		if !known {
			p = store.PendingDelete{Key: c.Key, Source: c.Instance, Title: c.Title, Item: c.Item, Detail: c.Path, ReadyAt: now.Unix(), DueAt: now.Add(delay).Unix()}
			if err := e.st.SchedulePendingDelete(ctx, p); err != nil {
				return err
			}
			scheduled++
		}
		if now.Unix() < p.DueAt {
			waiting++
			if nextDue == 0 || p.DueAt < nextDue {
				nextDue = p.DueAt
			}
			continue
		}
		if deleted >= deleteMaxPerRun {
			continue
		}
		// A file whose delete failed is tried again hourly, not at every
		// check, and only its first failure is reported.
		var lastFail time.Time
		if at, ok := e.deleteFailedAt.Load(c.Key); ok {
			lastFail = at.(time.Time)
			if now.Sub(lastFail) < deleteRetryAfter {
				continue
			}
		}
		status := "deleted"
		// The file must be the one that was scheduled. A replaced or upgraded
		// file starts its wait again.
		if p.Detail != "" && c.Path != "" && p.Detail != c.Path {
			status = "skipped: the file changed since it was scheduled"
			_ = e.st.DropPendingDelete(ctx, c.Key)
		} else if err := e.deleteOne(ctx, c); errors.Is(err, errAlreadyGone) || errors.Is(err, errNoLongerReady) || errors.Is(err, errShowNotFinished) {
			// Plex no longer has it, Sonarr no longer has its own copy, or
			// the show stopped being finished: nothing to delete or report.
			_ = e.st.DropPendingDelete(ctx, c.Key)
			e.log.Info("auto-delete: left alone", "title", c.Title, "item", c.Item, "why", err.Error())
			continue
		} else if err != nil {
			e.deleteFailedAt.Store(c.Key, now)
			e.log.Warn("auto-delete", "title", c.Title, "item", c.Item, "err", err, "next_try", "in an hour")
			if !lastFail.IsZero() {
				// Reported when it first failed; the history still shows it.
				e.logDelete(ctx, store.DeleteLogRow{Instance: c.Instance, Title: c.Title, Item: c.Item, Users: strings.Join(c.Users, ", "), Status: "still failing; tried again hourly"})
				continue
			}
			status = "failed"
			failed = append(failed, c.Title+" "+c.Item)
		} else {
			deleted++
			if c.Whole {
				gone[showOf(c)] = true
			}
			e.deleteFailedAt.Delete(c.Key)
			_ = e.st.DropPendingDelete(ctx, c.Key)
			e.log.Info("auto-delete removed a file", "instance", c.Instance, "title", c.Title, "item", c.Item)
		}
		e.logDelete(ctx, store.DeleteLogRow{Instance: c.Instance, Title: c.Title, Item: c.Item, Users: strings.Join(c.Users, ", "), Status: status})
	}
	// Something that no longer meets its rule (a rewatch started, the rule or
	// tag was removed) leaves the list and would have to wait again.
	for key, p := range pending {
		if !p.Kept && !ready[key] {
			_ = e.st.DropPendingDelete(ctx, key)
		}
	}
	// Files still inside their title's wait come due too.
	for _, c := range prev.Waiting {
		if c.DueAt > now.Unix() && (nextDue == 0 || c.DueAt < nextDue) {
			nextDue = c.DueAt
		}
	}
	// Come back when the next wait ends, not at the next regular check: a
	// 5-minute wait should mean 5 minutes, not up to 15.
	e.autoDeleteWhenDue(nextDue)
	msg := deletedText(deleted)
	if scheduled > 0 {
		msg += fmt.Sprintf(", %d newly scheduled", scheduled)
	}
	if waiting > 0 {
		msg += fmt.Sprintf(", %d waiting", waiting)
	}
	if n := len(prev.Skipped); n > 0 {
		msg += fmt.Sprintf(", %d held back by a check", n)
	}
	if n := len(prev.Problems); n > 0 {
		msg += fmt.Sprintf(", %s couldn't be checked", plural(n, "title"))
	}
	report(msg)
	if len(failed) > 0 {
		return errors.New("couldn't delete: " + strings.Join(failed, ", "))
	}
	return nil
}

// deleteNowMax caps one Delete now, so a mistake has a ceiling.
const deleteNowMax = 200

// DeleteNow deletes the chosen files at once, without the wait. It is what
// the Delete now button does after its preview, for files that are ready and
// for ones still inside their wait. Only files that pass every
// check right now are touched: each is looked up again here, so a file that
// has stopped being ready since the preview (someone started watching, a
// rule changed, it was kept) is left alone. It works while the master switch
// is off, because the person is choosing these files by hand.
func (e *Engine) DeleteNow(ctx context.Context, keys []string, report func(string)) error {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	prev, err := e.PreviewDeletes(ctx)
	if err != nil {
		return err
	}
	deleted, over := 0, 0
	var failed []string
	gone := map[string]bool{} // shows removed as a whole here: their files went with them
	for _, c := range append(append([]DeleteCandidate{}, prev.Ready...), prev.Waiting...) {
		if !want[c.Key] {
			continue
		}
		delete(want, c.Key)
		if gone[showOf(c)] {
			_ = e.st.DropPendingDelete(ctx, c.Key)
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if deleted+len(failed) >= deleteNowMax {
			over++
			continue
		}
		report(fmt.Sprintf("deleting %s %s", c.Title, c.Item))
		status := "deleted now"
		if err := e.deleteOne(ctx, c); errors.Is(err, errAlreadyGone) || errors.Is(err, errNoLongerReady) || errors.Is(err, errShowNotFinished) {
			_ = e.st.DropPendingDelete(ctx, c.Key)
			report(c.Title + " " + c.Item + " left alone: " + err.Error())
			continue
		} else if err != nil {
			status = "failed"
			failed = append(failed, c.Title+" "+c.Item)
			e.log.Warn("delete now", "title", c.Title, "item", c.Item, "err", err)
		} else {
			deleted++
			if c.Whole {
				gone[showOf(c)] = true
			}
			_ = e.st.DropPendingDelete(ctx, c.Key)
			e.log.Info("delete now removed a file", "instance", c.Instance, "title", c.Title, "item", c.Item)
		}
		e.logDelete(ctx, store.DeleteLogRow{Instance: c.Instance, Title: c.Title, Item: c.Item, Users: strings.Join(c.Users, ", "), Status: status})
	}
	msg := deletedText(deleted)
	if n := len(want); n > 0 {
		msg += fmt.Sprintf(", %d no longer ready so left alone", n)
	}
	if over > 0 {
		msg += fmt.Sprintf(", %d left for another go (at most %d at a time)", over, deleteNowMax)
	}
	report(msg)
	if len(failed) > 0 {
		return errors.New("couldn't delete: " + strings.Join(failed, ", "))
	}
	return nil
}

// deleteOne removes one file through whatever owns it.
func (e *Engine) deleteOne(ctx context.Context, c DeleteCandidate) error {
	if c.FromPlex {
		return e.deleteRecording(ctx, c)
	}
	a, err := e.arr(c.Instance)
	if err != nil {
		return err
	}
	if c.Whole {
		return e.deleteWholeShow(ctx, a, c)
	}
	// Unmonitor first, or Sonarr or Radarr would download it again.
	// If that fails, the file is left alone.
	if c.Kind == "series" {
		if err := a.do(ctx, http.MethodPut, "/episode/monitor", nil, map[string]any{"episodeIds": c.EpisodeIDs, "monitored": false}, nil); err != nil {
			return err
		}
		return a.do(ctx, http.MethodDelete, "/episodefile/"+strconv.FormatInt(c.FileID, 10), nil, nil, nil)
	}
	if err := a.do(ctx, http.MethodPut, "/movie/editor", nil, map[string]any{"movieIds": []int64{c.ArrID}, "monitored": false}, nil); err != nil {
		return err
	}
	return a.do(ctx, http.MethodDelete, "/moviefile/"+strconv.FormatInt(c.FileID, 10), nil, nil, nil)
}

// showOf names the show a file belongs to, so its files can be skipped once
// the show itself has gone. Recordings in Plex are not Sonarr's files.
func showOf(c DeleteCandidate) string {
	if c.FromPlex || c.Kind != "series" {
		return ""
	}
	return c.Instance + "|" + strconv.FormatInt(c.ArrID, 10)
}

// KeepFile takes a file off the schedule for good. AllowFile undoes that.
func (e *Engine) KeepFile(ctx context.Context, key, source, title, item string) error {
	if !strings.HasPrefix(key, "arr|") && !strings.HasPrefix(key, "plex|") {
		return errors.New("unknown file")
	}
	return e.st.KeepPendingDelete(ctx, store.PendingDelete{Key: key, Source: source, Title: title, Item: item})
}

func (e *Engine) AllowFile(ctx context.Context, key string) error {
	return e.st.DropPendingDelete(ctx, key)
}

// deleteSoon holds the one pending check that follows a watch, and the one
// set for when the next waiting file is due.
type deleteSoon struct {
	mu  sync.Mutex
	t   *time.Timer
	due *time.Timer
}

// autoDeleteWhenDue runs a check a few seconds after a waiting file's turn
// comes. Zero means nothing is waiting.
func (e *Engine) autoDeleteWhenDue(dueAt int64) {
	e.soon.mu.Lock()
	defer e.soon.mu.Unlock()
	if e.soon.due != nil {
		e.soon.due.Stop()
		e.soon.due = nil
	}
	if dueAt == 0 {
		return
	}
	wait := max(time.Until(time.Unix(dueAt, 0))+deleteDueSlack, deleteDueSlack)
	e.soon.due = time.AfterFunc(wait, func() {
		if e.ctx.Err() != nil || !e.AutoDeleteOn(e.ctx) {
			return
		}
		e.Jobs.Start(e.ctx, "auto-delete", e.RunAutoDeleteOnce)
	})
}

// deleteRetryAfter is how long a file whose delete failed waits for its
// next try. Run now tries at once (ForgetDeleteFailures).
var deleteRetryAfter = time.Hour

// ForgetDeleteFailures lets files whose delete failed be tried at the next
// run, after the cause may have been fixed. Only their first failure was
// reported, so a new failure is reported again.
func (e *Engine) ForgetDeleteFailures() {
	e.deleteFailedAt.Clear()
}

// deleteDueSlack keeps the due check clear of the second the wait ends.
var deleteDueSlack = 5 * time.Second

// autoDeleteSoon runs a check shortly after something was watched, and again
// when its playback stops, so a wait of 0 means minutes, not "at the next
// hourly check". A file is never deleted while it is still playing, so the
// check after the stop is usually the one that deletes. Old plays arriving
// from an import don't count: the hourly check covers those.
func (e *Engine) autoDeleteSoon(ev model.Event) {
	if ev.Media.Kind != model.Movie && ev.Media.Kind != model.Episode {
		return
	}
	if time.Since(ev.At) > 6*time.Hour {
		return
	}
	e.soon.mu.Lock()
	defer e.soon.mu.Unlock()
	if e.soon.t != nil {
		e.soon.t.Stop()
	}
	e.soon.t = time.AfterFunc(deleteSoonAfter, func() {
		if e.ctx.Err() != nil || !e.AutoDeleteOn(e.ctx) {
			return
		}
		e.Jobs.Start(e.ctx, "auto-delete", e.RunAutoDeleteOnce)
	})
}

// FoldSharedWait moves the old shared wait ("Time to change your mind") into
// each title's own wait, once, so a title's number of hours is the whole
// wait: a title at 0 with a shared 1 hour becomes 1 hour. The DVR wait and
// the wait for newly ticked titles get the same. Safe to call repeatedly.
func (e *Engine) FoldSharedWait(ctx context.Context) error {
	e.dvrMinutesOnce(ctx)
	o := e.AutoDeleteOptions(ctx)
	if o.DelayHours <= 0 {
		return nil
	}
	add := o.DelayHours * 60
	if err := e.st.AddDeleteWait(ctx, add); err != nil {
		return err
	}
	o.SetNewWaitMinutes(o.NewWaitMinutes() + add)
	o.DelayHours = 0
	if err := e.SetAutoDeleteOptions(ctx, o); err != nil {
		return err
	}
	if d := e.DVRRules(ctx); true {
		d.GraceMinutes += add
		if err := e.SetDVRRules(ctx, d); err != nil {
			return err
		}
	}
	e.log.Info("auto-delete: the shared wait is now part of each title's wait", "minutes_added", add)
	return nil
}

// autoDeleteEvery is how often the master switch's check runs. A title's wait
// counts from the last watch, so a 1-hour wait ends up to this long late.
const autoDeleteEvery = 10 * time.Minute

// RunAutoDelete checks every few minutes. It does nothing while the master switch is off.
func (e *Engine) RunAutoDelete(ctx context.Context) {
	if err := e.FoldSharedWait(ctx); err != nil {
		e.log.Warn("auto-delete: couldn't fold the shared wait into each title", "err", err)
	}
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if e.AutoDeleteOn(ctx) {
			e.Jobs.Start(ctx, "auto-delete", e.RunAutoDeleteOnce)
		}
		t.Reset(autoDeleteEvery)
	}
}

// logDelete records a delete attempt and announces it.
func (e *Engine) logDelete(ctx context.Context, r store.DeleteLogRow) {
	_ = e.st.LogDelete(ctx, r)
	status := strings.TrimSpace(r.Status)
	switch {
	case strings.HasPrefix(status, "deleted"):
		// Sonarr and Radarr announce their own deletes (notify_arr.go), so
		// one that went through them isn't announced a second time here.
		if _, err := e.arr(r.Instance); err == nil {
			return
		}
		e.Notify(Notice{Event: "deleted", Title: r.Title + " " + r.Item, URL: "/autodelete", Dedupe: r.Instance + "|" + r.Title + "|" + r.Item,
			Fields: [][2]string{{"From", r.Instance}, {"Watched by", r.Users}}})
	case strings.HasPrefix(status, "failed"):
		e.Notify(Notice{Event: "delete_failed", Title: r.Title + " " + r.Item, URL: "/autodelete", Dedupe: r.Instance + "|" + r.Title + "|" + r.Item,
			Fields: [][2]string{{"From", r.Instance}}, Description: "The delete was refused. Details are in Auto-Delete History and the log."})
	}
}

// dvrMinutesOnce: when waits moved to minutes, everything ticked was to wait
// 5 minutes, once (the titles' waits changed in store version 15). The DVR
// recordings' wait follows if any are ticked. It runs once ever.
func (e *Engine) dvrMinutesOnce(ctx context.Context) {
	const done = "autodelete|dvr_minutes_once"
	if v, _ := e.st.GetKV(ctx, done); v != "" {
		return
	}
	d := e.DVRRules(ctx)
	if len(d.Libraries) > 0 && (d.Whole || len(d.Shows) > 0) {
		d.GraceMinutes = 5
		if err := e.SetDVRRules(ctx, d); err != nil {
			return
		}
	}
	_ = e.st.SetKV(ctx, done, "1")
}

// deletedText starts an auto-delete job's result.
func deletedText(n int) string {
	if n == 0 {
		return "nothing deleted"
	}
	return fmt.Sprintf("deleted %d", n)
}
