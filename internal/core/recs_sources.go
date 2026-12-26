package core

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Each person chooses which of their data feeds recommendations. Adult
// sources start unchecked, and nothing adult is recommended unless one is
// chosen or "include adult" is ticked.

// RecSource is one thing recommendations can draw on.
type RecSource struct {
	ID      string
	Label   string
	Group   string
	Adult   bool
	Checked bool
}

const (
	recSrcRatings     = "ratings"
	recSrcPlexRatings = "plex-ratings"
	recSrcPrivate     = "private"
	recSrcPlays       = "plays:"
	recSrcArr         = "arr:"
	recSourcesKey     = "rec_sources|"
	recLastKey        = "rec_last|"
)

var playFamilyNames = map[string]string{
	"plex": "Plex", "trakt": "Trakt", "simkl": "Simkl", "tautulli": "Tautulli", "crosswatch": "CrossWatch",
	"plekt": "Plekt", "floppy": "Floppy", "jellyfin": "Jellyfin", "emby": "Emby", "netflix": "Netflix",
	"disneyplus": "Disney+", "hulu": "Hulu", "primevideo": "Prime Video", "max": "Max", "manual": "Marked by hand",
	"letterboxd": "Letterboxd", "imdb": "IMDb", "import": "Imported files",
}

func playFamilyLabel(f string) string {
	if n := playFamilyNames[f]; n != "" {
		return n
	}
	if f == "" {
		return "Other"
	}
	return strings.ToUpper(f[:1]) + f[1:]
}

// RecSources lists every available source with this person's saved choice.
func (e *Engine) RecSources(ctx context.Context, user string) []RecSource {
	out := []RecSource{
		{ID: recSrcRatings, Label: "Your ratings here (including Trakt and Simkl imports)", Group: "Ratings"},
		{ID: recSrcPlexRatings, Label: "Ratings in Plex", Group: "Ratings"},
	}
	fams, _ := e.st.PlaySourceFamilies(ctx)
	for _, f := range fams {
		out = append(out, RecSource{ID: recSrcPlays + f.Name, Label: playFamilyLabel(f.Name), Group: "Watch history from"})
	}
	if len(e.cfg.PrivateLibraries) > 0 {
		out = append(out, RecSource{ID: recSrcPrivate, Label: "Plays from private libraries", Group: "Watch history from", Adult: true})
	}
	arr := append([]config.ArrInstance(nil), e.cfg.Arr...)
	sort.SliceStable(arr, func(a, b int) bool { return arr[a].Name < arr[b].Name })
	for _, in := range arr {
		out = append(out, RecSource{ID: recSrcArr + in.Name, Label: in.Name + " (" + in.Kind + ")", Group: "Your collections", Adult: in.Adult})
	}
	saved := e.SavedRecSources(ctx, user)
	chosen := map[string]bool{}
	for _, id := range saved {
		chosen[id] = true
	}
	for i := range out {
		if saved == nil {
			out[i].Checked = !out[i].Adult // a new source starts on, unless it's adult
		} else {
			out[i].Checked = chosen[out[i].ID]
		}
	}
	return out
}

// SavedRecSources returns the ids a person chose, or nil if they never chose.
func (e *Engine) SavedRecSources(ctx context.Context, user string) []string {
	v, _ := e.st.GetKV(ctx, recSourcesKey+user)
	if v == "" {
		return nil
	}
	var ids []string
	if json.Unmarshal([]byte(v), &ids) != nil || len(ids) == 0 {
		return nil
	}
	return ids
}

func (e *Engine) SaveRecSources(ctx context.Context, user string, ids []string) error {
	b, _ := json.Marshal(ids)
	return e.st.SetKV(ctx, recSourcesKey+user, string(b))
}

type recSelection struct {
	ratings, plexRatings bool
	families             string // "" = every source, "none", or ",plex,trakt,"
	private              bool
	arr                  []config.ArrInstance
	adultNames           []string
}

func (s recSelection) arrNames() []string {
	out := make([]string, len(s.arr))
	for i, a := range s.arr {
		out[i] = a.Name
	}
	return out
}

func (e *Engine) resolveRecSources(ctx context.Context, req RecRequest) recSelection {
	chosen := map[string]bool{}
	if req.Sources == nil {
		for _, s := range e.RecSources(ctx, req.User) {
			chosen[s.ID] = s.Checked
		}
	} else {
		for _, id := range req.Sources {
			chosen[id] = true
		}
	}
	sel := recSelection{ratings: chosen[recSrcRatings], plexRatings: chosen[recSrcPlexRatings], private: req.IncludeAdult}
	if chosen[recSrcPrivate] {
		sel.private = true
		sel.adultNames = append(sel.adultNames, "private libraries")
	}
	fams, _ := e.st.PlaySourceFamilies(ctx)
	var picked []string
	for _, f := range fams {
		if chosen[recSrcPlays+f.Name] {
			picked = append(picked, f.Name)
		}
	}
	switch {
	case len(picked) == 0:
		sel.families = "none"
	case len(picked) < len(fams):
		sel.families = "," + strings.Join(picked, ",") + ","
	}
	for _, in := range e.cfg.Arr {
		if chosen[recSrcArr+in.Name] {
			sel.arr = append(sel.arr, in)
			if in.Adult {
				sel.adultNames = append(sel.adultNames, in.Name)
			}
		}
	}
	return sel
}

// ---------- keeping the page filled ----------

// saveLastRecRequest remembers a person's choices so the daily refresh asks
// the same way. A one-off note isn't repeated.
func (e *Engine) saveLastRecRequest(ctx context.Context, req RecRequest) {
	req.Note, req.Sources = "", nil
	req.AllowClaude = false // an OK covers one request, never the automatic ones
	if b, err := json.Marshal(req); err == nil {
		_ = e.st.SetKV(ctx, recLastKey+req.User, string(b))
	}
}

func (e *Engine) lastRecRequest(ctx context.Context, user string) (RecRequest, bool) {
	v, _ := e.st.GetKV(ctx, recLastKey+user)
	var req RecRequest
	if v == "" || json.Unmarshal([]byte(v), &req) != nil {
		return RecRequest{}, false
	}
	req.User = user
	req.AllowClaude = false
	if req.Provider == "claude" || req.Provider == "both" {
		req.Provider = "auto" // automatic runs never use Claude
	}
	req.AllowClaude = false
	return req, true
}

// RefreshRecs starts a new run for one person with their last choices.
// Automatic runs never use Claude. When no service answers (out of credit,
// rate limited, down), the run is tried again sooner than the next refresh.
func (e *Engine) RefreshRecs(user string) bool {
	if !e.CanRecommendAutomatically() {
		return false // automatic runs never use Claude
	}
	req, ok := e.lastRecRequest(e.ctx, user)
	if !ok {
		return false
	}
	req.AllowClaude = false
	req.Count = min(max(req.Count, 5), recRefreshAdd) // a long list is built on request, not every day
	return e.Jobs.Start(e.ctx, "recommendations", func(ctx context.Context, report func(string)) error {
		answered, err := e.recommend(ctx, req, report)
		if answered {
			e.recRetryClear(ctx, user)
		} else if ctx.Err() == nil {
			if at := e.recFailed(ctx, user, time.Now()); !at.IsZero() {
				report("It tries again after " + at.Format("15:04") + ".")
			}
		}
		return err
	})
}

// ---------- trying a failed automatic run again sooner ----------

const recRetryKey = "rec_retry:"

// recRetryAfter is how long after a failed automatic run it's tried again.
// Each further wait is twice as long, so one busy evening can't use them all
// up. There are at most recRetriesADay in 24 hours; after that it waits for
// the usual refresh.
var recRetryAfter = 90 * time.Minute

const recRetriesADay = 3

type recRetry struct {
	Next  int64   `json:"next"`  // when to try again (0: not waiting)
	Tries []int64 `json:"tries"` // retries started, last 24 hours
}

func (e *Engine) recRetryState(ctx context.Context, user string) recRetry {
	var r recRetry
	if v, _ := e.st.GetKV(ctx, recRetryKey+user); v != "" {
		json.Unmarshal([]byte(v), &r)
	}
	return r
}

func (e *Engine) recRetrySave(ctx context.Context, user string, r recRetry) {
	if r.Next == 0 && len(r.Tries) == 0 {
		_ = e.st.SetKV(ctx, recRetryKey+user, "")
		return
	}
	if b, err := json.Marshal(r); err == nil {
		_ = e.st.SetKV(ctx, recRetryKey+user, string(b))
	}
}

func (e *Engine) recRetryClear(ctx context.Context, user string) {
	if r := e.recRetryState(ctx, user); r.Next != 0 || len(r.Tries) > 0 {
		e.recRetrySave(ctx, user, recRetry{})
	}
}

// recFailed notes a run where no service answered and says when it's tried
// again (zero: not before the usual refresh, the day's retries are used up).
func (e *Engine) recFailed(ctx context.Context, user string, now time.Time) time.Time {
	r := e.recRetryState(ctx, user)
	var tries []int64
	for _, t := range r.Tries {
		if now.Sub(time.Unix(t, 0)) < 24*time.Hour {
			tries = append(tries, t)
		}
	}
	r.Tries, r.Next = tries, 0
	if len(tries) < recRetriesADay {
		r.Next = now.Add(recRetryAfter << len(tries)).Unix()
	}
	e.recRetrySave(ctx, user, r)
	if r.Next == 0 {
		e.log.Warn("automatic recommendations got nothing; no retries left today, waiting for the usual refresh", "user", user)
		return time.Time{}
	}
	e.log.Warn("automatic recommendations got nothing; trying again sooner", "user", user, "at", time.Unix(r.Next, 0).Format("15:04"))
	return time.Unix(r.Next, 0)
}

// recRetryDue says a retry is due now.
func (e *Engine) recRetryDue(ctx context.Context, user string, now time.Time) bool {
	r := e.recRetryState(ctx, user)
	return r.Next != 0 && now.Unix() >= r.Next
}

func (e *Engine) recRetryStarted(ctx context.Context, user string, now time.Time) {
	r := e.recRetryState(ctx, user)
	r.Next = 0
	r.Tries = append(r.Tries, now.Unix())
	e.recRetrySave(ctx, user, r)
}

// RecRetryAt is when a failed automatic run is tried again (0: none waiting).
func (e *Engine) RecRetryAt(ctx context.Context, user string) int64 {
	return e.recRetryState(ctx, user).Next
}

// RunRecRefresh keeps recommendations current: once every REC_REFRESH_HOURS
// for each person who has asked for them before.
func (e *Engine) RunRecRefresh(ctx context.Context) {
	// Recommendations made before plots and ratings were shown get them now.
	if n := e.FillMissingRecDetails(ctx); n > 0 {
		e.log.Info("added plots and ratings to earlier recommendations", "count", n)
	}
	if n := e.BackfillRecWatched(ctx); n > 0 {
		e.log.Info("recorded titles marked already watched on their release dates", "count", n)
	}
	if n := e.MoveTraktWatchlistToIgnored(ctx); n > 0 {
		e.log.Info("moved the Trakt watchlist to ignored recommendations", "count", n)
	}
	if n := e.FixRecWatchedDates(ctx); n > 0 {
		e.log.Info("moved plays marked already watched to their release dates", "count", n)
	}
	every := e.cfg.RecRefresh
	if every <= 0 {
		return
	}
	t := time.NewTicker(20 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !e.CanRecommendAutomatically() || e.Jobs.AnyRunning() {
			continue
		}
		users, err := e.st.RecUsers(ctx)
		if err != nil {
			continue
		}
		e.recRefreshTick(ctx, users, every, time.Now())
	}
}

// recRefreshTick starts the run of the first person who is due: the usual
// refresh, or a sooner retry after a run where no service answered.
func (e *Engine) recRefreshTick(ctx context.Context, users []string, every time.Duration, now time.Time) {
	for _, u := range users {
		last, err := e.st.LastRecRunAt(ctx, u)
		if err != nil {
			continue
		}
		retry := e.recRetryDue(ctx, u, now)
		if !retry && now.Sub(time.Unix(last, 0)) < every {
			continue
		}
		before := e.recRetryState(ctx, u)
		if retry { // counted before it starts, so its own result can't be overwritten
			e.recRetryStarted(ctx, u, now)
		}
		if e.RefreshRecs(u) {
			return // one person at a time; the next tick takes the next
		}
		if retry {
			e.recRetrySave(ctx, u, before)
		}
	}
}

// RecRefreshEvery is how often recommendations refresh (0 = off).
func (e *Engine) RecRefreshEvery() time.Duration { return e.cfg.RecRefresh }

// LastRecCount is how many titles a person last asked for (20 at first).
func (e *Engine) LastRecCount(ctx context.Context, user string) int {
	if req, ok := e.lastRecRequest(ctx, user); ok && req.Count > 0 {
		return min(req.Count, RecMax)
	}
	return 20
}
