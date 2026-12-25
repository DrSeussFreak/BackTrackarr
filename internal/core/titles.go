package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// Show, season, episode and movie pages, and Mark as watched.
//
// Mark as watched records plays here and sends them to the connected
// services like any other play. Plex is changed only for the server owner's
// own account, and only for items Plex still shows as unwatched: an item Plex
// already has as watched keeps its date and play count. Nothing is un-watched.

const (
	manualSource  = "manual"
	plexMarkedKV  = "plexmarked|" // + rating key: when this app marked it, so the scan doesn't count it twice
	episodeListKV = "tvlist|"
)

// Episode is one episode of a show, from every place that knows about it.
type Episode struct {
	Season   int
	Number   int
	Title    string
	Released string // YYYY-MM-DD, "" when unknown
	MediaID  int64  // 0 until it has been recorded here
	Plays    int
	First    int64
	Last     int64
	InPlex   bool
	ids      model.IDs // a special's, to tell two with one number apart
}

func (ep Episode) Watched() bool { return ep.Plays > 0 }

// Aired reports whether the episode is out. One with no date counts as out.
func (ep Episode) Aired() bool {
	return ep.Released == "" || ep.Released <= time.Now().Format("2006-01-02")
}

type tvEpisode struct {
	S int    `json:"s"`
	E int    `json:"e"`
	T string `json:"t"`
	D string `json:"d"`
}

// tmdbEpisodes lists a show's episodes from TMDB, for shows Plex doesn't
// have. Kept for a month.
func (e *Engine) tmdbEpisodes(ctx context.Context, show string) []tvEpisode {
	if e.cfg.TMDBKey == "" {
		return nil
	}
	h, err := e.lookup(ctx, "show", show, 0)
	if err != nil || h == nil || h.IDs.TMDB == 0 {
		return nil
	}
	key := fmt.Sprintf("%s%d|%s", episodeListKV, h.IDs.TMDB, time.Now().Format("2006-01"))
	if v, _ := e.st.GetKV(ctx, key); v != "" {
		var out []tvEpisode
		if json.Unmarshal([]byte(v), &out) == nil {
			return out
		}
	}
	var tv struct {
		Seasons []struct {
			Number int `json:"season_number"`
		} `json:"seasons"`
	}
	if err := e.tmdb(ctx, fmt.Sprintf("/tv/%d", h.IDs.TMDB), nil, &tv); err != nil {
		return nil
	}
	// Seasons are fetched a few at a time: a long-running show has dozens.
	var nums []int
	for _, s := range tv.Seasons {
		if s.Number != 0 { // specials aren't part of "the whole show"
			nums = append(nums, s.Number)
		}
	}
	seasons := make([][]tvEpisode, len(nums))
	var failed atomic.Bool
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, n := range nums {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if failed.Load() {
				return
			}
			var season struct {
				Episodes []struct {
					Number int    `json:"episode_number"`
					Name   string `json:"name"`
					Air    string `json:"air_date"`
				} `json:"episodes"`
			}
			if err := e.tmdb(ctx, fmt.Sprintf("/tv/%d/season/%d", h.IDs.TMDB, n), url.Values{}, &season); err != nil {
				failed.Store(true)
				return
			}
			for _, ep := range season.Episodes {
				seasons[i] = append(seasons[i], tvEpisode{n, ep.Number, ep.Name, ep.Air})
			}
		}()
	}
	wg.Wait()
	if failed.Load() {
		return nil // a partial list would make "the whole show" a lie
	}
	var out []tvEpisode
	for _, eps := range seasons {
		if len(out) > 5000 {
			break
		}
		out = append(out, eps...)
	}
	if b, err := json.Marshal(out); err == nil && len(out) > 0 {
		_ = e.st.SetKV(ctx, key, string(b))
	}
	return out
}

// ShowEpisodes lists every known episode of a show with a person's plays:
// what's in the Plex library, what has been recorded here, and (for a show
// Plex doesn't have) TMDB's episode list.
func (e *Engine) ShowEpisodes(ctx context.Context, show, user string) ([]Episode, error) {
	type key struct{ s, n, again int }
	all := map[key]*Episode{}
	get := func(s, n int) *Episode {
		k := key{s, n, 0}
		if all[k] == nil {
			all[k] = &Episode{Season: s, Number: n}
		}
		return all[k]
	}
	inPlex, err := e.st.PlexEpisodes(ctx, show)
	if err != nil {
		return nil, err
	}
	if len(inPlex) == 0 && e.lookInPlex(ctx, "show", show) {
		if inPlex, err = e.st.PlexEpisodes(ctx, show); err != nil {
			return nil, err
		}
	}
	for _, p := range inPlex {
		ep := get(p.Season, p.Episode)
		ep.Title, ep.Released, ep.InPlex = p.Title, p.Released, true
		if p.Season == 0 {
			ep.ids = plexIDs(p.Raw)
		}
	}
	if len(inPlex) == 0 {
		// The first look at a show Plex doesn't have asks TMDB for every
		// season; the page doesn't wait past its budget for that.
		for _, t := range budgeted(ctx, 2*pageBudget, func(ctx context.Context) []tvEpisode { return e.tmdbEpisodes(ctx, show) }) {
			ep := get(t.S, t.E)
			ep.Title, ep.Released = t.T, t.D
		}
	}
	recorded, err := e.st.ShowEpisodes(ctx, show, user)
	if err != nil {
		return nil, err
	}
	for _, r := range recorded {
		ep := get(r.Season, r.Episode)
		if r.Season == 0 { // an older special can have had the number of a newer one
			for i := 1; ep.ids.Differs(r.IDs) || r.IDs.Empty() && model.BeforeAiring(r.Last, ep.Released); i++ {
				k := key{r.Season, r.Episode, i}
				if all[k] == nil {
					all[k] = &Episode{Season: r.Season, Number: r.Episode}
				}
				ep = all[k]
			}
			ep.ids.Merge(r.IDs)
		}
		if ep.MediaID != 0 { // the same episode stored twice: add its plays together
			ep.Plays += r.Plays
			ep.Last = max(ep.Last, r.Last)
			if r.First > 0 && (ep.First == 0 || r.First < ep.First) {
				ep.First = r.First
			}
			continue
		}
		ep.MediaID, ep.Plays, ep.First, ep.Last = r.MediaID, r.Plays, r.First, r.Last
		if ep.Title == "" {
			ep.Title = r.Title
		}
	}
	out := make([]Episode, 0, len(all))
	for _, ep := range all {
		out = append(out, *ep)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Season != out[b].Season {
			return out[a].Season < out[b].Season
		}
		if out[a].Number != out[b].Number {
			return out[a].Number < out[b].Number
		}
		return out[a].MediaID < out[b].MediaID
	})
	return out, nil
}

// ---------- Mark as watched ----------

// MarkRequest says what to mark, for whom, and when it was watched.
type MarkRequest struct {
	Kind    string // movie | episode | season | show
	MediaID int64  // movie or episode
	Show    string
	Season  int
	Episode int // with kind season: just this one episode
	User    string
	When    string    // now | release | at
	At      time.Time // for "at"
	// For a show marked at release: hints when nothing better says when
	// it first aired (from a recommendation).
	ShowTMDB, ShowYear int
}

type markItem struct {
	media    model.Media // has an ID when it is already recorded
	label    string
	released string
	plexKey  string // set when Plex has it and shows it unwatched for the owner
	private  bool
	at       time.Time
	aired    *showDates // a show's dates, for marking at release
}

// MarkPlan is what a Mark as watched would do, shown before it runs.
type MarkPlan struct {
	Title     string
	User      string
	When      string
	Here      int      // plays that will be recorded
	Already   int      // skipped: this person already has a play
	Unaired   int      // skipped: not out yet
	NoDate    int      // "at release" items with no known date; they use today
	Services  []string // where the plays will be sent
	NotSent   string   // why they won't be sent anywhere, when Services is empty
	Private   int      // from private libraries: recorded here only
	Plex      int      // items that will be marked watched in Plex
	PlexNote  string   // one sentence on what happens in Plex
	First     string   // first and last item, to show the range
	Last      string
	items     []markItem
	plexOwner bool
}

func (e *Engine) plexOwnerName(ctx context.Context) string {
	if e.plex == nil {
		return ""
	}
	users, err := e.PlexUsers(ctx)
	if err != nil {
		return ""
	}
	for _, u := range users {
		if u.Owner {
			return u.Name
		}
	}
	return ""
}

func releaseTime(day string, year int) (time.Time, bool) {
	if t, err := time.ParseInLocation("2006-01-02", day, time.Local); err == nil {
		return t.Add(20 * time.Hour), true // the evening it came out
	}
	if year > 0 {
		return time.Date(year, 1, 1, 12, 0, 0, 0, time.Local), false
	}
	return time.Time{}, false
}

// PlanMark works out what a Mark as watched would do. It changes nothing.
func (e *Engine) PlanMark(ctx context.Context, req MarkRequest) (*MarkPlan, error) {
	if req.User == "" {
		req.User = e.defaultUser(ctx)
	}
	if req.When == "at" && (req.At.IsZero() || req.At.After(time.Now().Add(time.Minute))) {
		return nil, errors.New("choose a date and time that isn't in the future")
	}
	plan := &MarkPlan{User: req.User, When: req.When}
	owner := e.plexOwnerName(ctx)
	plan.plexOwner = owner != "" && strings.EqualFold(owner, req.User)

	switch req.Kind {
	case "movie", "episode":
		m, err := e.st.GetMedia(ctx, req.MediaID)
		if err != nil {
			return nil, errors.New("that title is no longer here")
		}
		plan.Title = m.Display()
		it := markItem{media: m, label: m.Display()}
		if m.Kind == model.Movie {
			if hits, _ := e.st.PlexMovies(ctx, m.Title, m.Year); len(hits) > 0 {
				it.released, it.private = hits[0].Released, e.IsPrivateSection(hits[0].Section, "")
				if plan.plexOwner {
					it.plexKey = e.unwatchedInPlex(ctx, hits[0].RatingKey)
				}
			}
		} else {
			eps, _ := e.st.PlexEpisodes(ctx, m.ShowTitle)
			for _, p := range eps {
				if p.Season == m.Season && p.Episode == m.Episode {
					it.released, it.private = p.Released, e.IsPrivateSection(p.Section, "")
					if plan.plexOwner {
						it.plexKey = e.unwatchedInPlex(ctx, p.RatingKey)
					}
					break
				}
			}
			if it.released == "" {
				for _, t := range e.tmdbEpisodes(ctx, m.ShowTitle) {
					if t.S == m.Season && t.E == m.Episode {
						it.released = t.D
					}
				}
			}
		}
		plan.items = []markItem{it}
	case "show", "season":
		if req.Show == "" {
			return nil, errors.New("no show was named")
		}
		plan.Title = req.Show
		if req.Kind == "season" {
			plan.Title = fmt.Sprintf("%s, season %d", req.Show, req.Season)
			if req.Episode > 0 {
				plan.Title = fmt.Sprintf("%s · S%02dE%02d", req.Show, req.Season, req.Episode)
			}
		}
		eps, err := e.ShowEpisodes(ctx, req.Show, req.User)
		if err != nil {
			return nil, err
		}
		unwatched, private := map[[2]int]string{}, false
		if shows, _ := e.st.PlexShows(ctx, req.Show); len(shows) > 0 {
			private = e.IsPrivateSection(shows[0].Section, "")
			if plan.plexOwner {
				for _, sh := range shows {
					leaves, err := e.plex.Leaves(ctx, sh.RatingKey)
					if err != nil {
						plan.PlexNote = "Plex couldn't be reached, so it will be left as it is."
						unwatched = map[[2]int]string{}
						break
					}
					for _, l := range leaves {
						if l.ViewCount == 0 {
							unwatched[[2]int{l.ParentIndex, l.Index}] = l.RatingKey
						}
					}
				}
			}
		}
		var dates *showDates
		if req.When == "release" {
			dates = e.showDater(ctx, req.Show, req.ShowTMDB, req.ShowYear)
		}
		var known model.Media // any recorded episode carries the show's ids
		for _, ep := range eps {
			if ep.MediaID != 0 {
				known, _ = e.st.GetMedia(ctx, ep.MediaID)
				break
			}
		}
		for _, ep := range eps {
			if req.Kind == "season" && (ep.Season != req.Season || (req.Episode > 0 && ep.Number != req.Episode)) {
				continue
			}
			if req.Kind == "show" && ep.Season == 0 {
				continue // specials are marked from their own season page
			}
			m := model.Media{Kind: model.Episode, ShowTitle: req.Show, Season: ep.Season, Episode: ep.Number, Title: ep.Title, ShowIDs: known.ShowIDs}
			if ep.MediaID != 0 {
				if got, err := e.st.GetMedia(ctx, ep.MediaID); err == nil {
					m = got
				}
			}
			if !ep.Aired() {
				plan.Unaired++
				continue
			}
			plan.items = append(plan.items, markItem{media: m, label: fmt.Sprintf("S%02dE%02d", ep.Season, ep.Number),
				released: ep.Released, plexKey: unwatched[[2]int{ep.Season, ep.Number}], private: private, aired: dates})
		}
	default:
		return nil, errors.New("unknown kind of title")
	}

	now := time.Now()
	kept := plan.items[:0]
	for _, it := range plan.items {
		if it.media.ID != 0 && e.st.HasPlay(ctx, it.media.ID, req.User) {
			plan.Already++
			// Recorded here, yet Plex disagrees: Plex is still brought into line.
			if it.plexKey == "" {
				continue
			}
			it.at = time.Time{}
			kept = append(kept, it)
			continue
		}
		switch req.When {
		case "at":
			it.at = req.At
		case "release":
			t, exact := releaseTime(it.released, it.media.Year)
			if it.aired != nil && (!exact || t.After(now)) {
				t, exact = it.aired.at(it.media.Season, it.media.Episode, it.media.Title, it.media.Year)
			}
			if t.IsZero() || t.After(now) {
				t, exact = now, false
			}
			if !exact {
				plan.NoDate++
			}
			it.at = t
		default:
			it.at = now
		}
		plan.Here++
		if it.private {
			plan.Private++
		}
		kept = append(kept, it)
	}
	plan.items = kept
	for _, it := range plan.items {
		if it.plexKey != "" {
			plan.Plex++
		}
	}
	if len(plan.items) > 0 {
		plan.First, plan.Last = plan.items[0].label, plan.items[len(plan.items)-1].label
	}

	sample := model.Event{User: req.User, Owner: plan.plexOwner || owner == ""}
	switch {
	case plan.Here == 0:
	case plan.Private == plan.Here:
		plan.NotSent = "These are from a private library, so they stay here and go nowhere else."
	case !e.allowed(sample):
		plan.NotSent = e.PersonName(ctx, req.User) + "'s plays aren't sent to other services. Change that on Setup."
	default:
		for _, s := range e.sinks {
			if s.Ready(ctx) {
				plan.Services = append(plan.Services, s.Label())
			}
		}
		if len(plan.Services) == 0 {
			plan.NotSent = "No other service is connected, so they are recorded here only."
		}
	}
	if plan.PlexNote == "" {
		switch {
		case e.plex == nil:
		case !plan.plexOwner:
			plan.PlexNote = "Plex isn't changed: only the server owner's own account (" + owner + ") is ever marked."
		case plan.Plex == 0:
			plan.PlexNote = "Plex already shows all of this as watched, or doesn't have it, so Plex isn't changed."
		default:
			plan.PlexNote = "Plex is changed only where it still shows something unwatched. Anything it already has as watched keeps its date and play count."
		}
	}
	return plan, nil
}

// unwatchedInPlex returns the rating key if the owner hasn't watched the
// item in Plex, else "".
func (e *Engine) unwatchedInPlex(ctx context.Context, ratingKey string) string {
	raws, err := e.plex.MetadataRaw(ctx, []string{ratingKey})
	if err != nil || len(raws) == 0 {
		return ""
	}
	it, err := plex.ParseLibItem(raws[0])
	if err != nil || it.ViewCount > 0 {
		return ""
	}
	return ratingKey
}

// markBatch is how many plays Mark writes in one transaction.
const markBatch = 200

// Mark carries out a plan made a moment ago from the same request. Plex is
// touched only when alsoPlex is set.
func (e *Engine) Mark(ctx context.Context, req MarkRequest, alsoPlex bool, report func(string)) (string, error) {
	plan, err := e.PlanMark(ctx, req)
	if err != nil {
		return "", err
	}
	recorded, inPlex, failed := 0, 0, 0
	// Plays are written markBatch at a time, each batch in one transaction:
	// a whole series is a few commits instead of one per episode, and caches
	// built from plays are rebuilt once per batch.
	for start := 0; start < len(plan.items) && ctx.Err() == nil; start += markBatch {
		batch := plan.items[start:min(start+markBatch, len(plan.items))]
		ok, bad := 0, 0
		err := e.st.InTx(ctx, func(ctx context.Context) error {
			ok, bad = 0, 0
			for i, it := range batch {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if it.at.IsZero() {
					continue
				}
				if len(plan.items) > 1 {
					report(fmt.Sprintf("marking %d of %d: %s", start+i+1, len(plan.items), it.label))
				}
				ev := model.Event{Action: model.ActWatched, Media: it.media, User: plan.User, Owner: plan.plexOwner,
					Progress: 100, At: it.at, Source: manualSource, Private: it.private}
				if err := e.Ingest(ctx, ev, false); err != nil {
					bad++
					continue
				}
				ok++
			}
			return nil
		})
		if err != nil {
			for _, it := range batch {
				if !it.at.IsZero() {
					failed++
				}
			}
			continue
		}
		recorded += ok
		failed += bad
	}
	e.Wake() // what was queued for other services in those batches
	// Plex is asked outside any transaction, so the database isn't held
	// while it answers.
	for _, it := range plan.items {
		if ctx.Err() != nil {
			break
		}
		if alsoPlex && it.plexKey != "" && plan.plexOwner {
			// Noted first, so the library scan never counts this as a second play.
			_ = e.st.SetKV(ctx, plexMarkedKV+it.plexKey, strconv.FormatInt(time.Now().Unix(), 10))
			if err := e.plex.MarkWatched(ctx, it.plexKey); err != nil {
				failed++
				continue
			}
			inPlex++
		}
	}
	sum := fmt.Sprintf("Marked %s as watched: %d recorded", plan.Title, recorded)
	if inPlex > 0 {
		sum += fmt.Sprintf(", %d marked in Plex", inPlex)
	}
	if plan.Already > 0 {
		sum += fmt.Sprintf(", %d already recorded", plan.Already)
	}
	if failed > 0 {
		return sum, fmt.Errorf("%s, %d failed", sum, failed)
	}
	return sum + ".", nil
}

// markedByThisApp reports whether a Plex view came from Mark as watched here.
func (e *Engine) markedByThisApp(ctx context.Context, ratingKey string, viewedAt int64) bool {
	v, _ := e.st.GetKV(ctx, plexMarkedKV+ratingKey)
	at, _ := strconv.ParseInt(v, 10, 64)
	return at > 0 && viewedAt >= at-60 && viewedAt <= at+600
}
