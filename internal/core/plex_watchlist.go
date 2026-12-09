package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Watchlist → Plex: the watchlist's movies and shows are added to the
// owner's online Plex watchlist, so Plex apps and Plezy show them.
//
//   - Add-only. Nothing is ever removed from the Plex watchlist and no other
//     Plex data changes; a title removed here stays on Plex. A title this app
//     added once is not added again, so one removed in Plex stays removed.
//   - Runs only with PLEX_ALLOW_WRITES and PLEX_WATCHLIST_PUSH both on.
//   - Owner only: it uses the owner's token, the same one Mark as watched
//     uses (e.plex), and never acts for anyone else.
//   - About 2 requests a second, at most plexWatchlistMaxAdds adds and
//     plexWatchlistMaxRequests requests a run. What's left continues on the
//     next run, which comes sooner while anything is left.

const (
	PlexWatchlistJob    = "watchlist → plex"
	plexWatchlistLastKV = "plexwl|last"
	plexWatchlistKeyKV  = "plexwl|key|"  // watch item id -> Plex key, or "-<unix>" when not found
	plexWatchlistSentKV = "plexwl|sent|" // Plex key -> when this app added it
	plexWatchlistMissed = 200            // not-found titles kept for the Watchlist page
)

// Overridable in tests, which use a fake plex.tv.
var (
	plexDiscoverURL          = plex.DiscoverURL
	plexMetadataURL          = plex.MetadataURL
	plexDiscoverEvery        = 500 * time.Millisecond
	plexWatchlistMaxAdds     = 200
	plexWatchlistMaxRequests = 600
	plexWatchlistNotFoundTTL = 7 * 24 * time.Hour // look a not-found title up again after this
	plexWatchlistEvery       = 24 * time.Hour
	plexWatchlistSoon        = 10 * time.Minute // next run while titles are left over
	plexWatchlistDebounce    = 2 * time.Minute  // after the watchlist changes, wait for it to settle
	plexWatchlistCheck       = time.Minute
)

// ErrPlexWatchlistOff means the setting is off.
var ErrPlexWatchlistOff = errors.New("adding your watchlist to Plex is off (Settings → Plex → Add my watchlist to Plex's watchlist)")

// PlexWatchlistRun is what the last run did.
type PlexWatchlistRun struct {
	At       int64    `json:"at"`
	Added    int      `json:"added"`
	Already  int      `json:"already"`
	NotFound int      `json:"not_found"`
	Failed   int      `json:"failed,omitempty"`
	Left     int      `json:"left,omitempty"` // not reached this run; next run continues
	Missing  []string `json:"missing,omitempty"`
	Err      string   `json:"err,omitempty"`
}

// PlexWatchlistOn reports whether the push is allowed to run.
func (e *Engine) PlexWatchlistOn() bool { return e.plexWatchlistReady() == nil }

func (e *Engine) plexWatchlistReady() error {
	if err := e.writesAllowed(); err != nil {
		return err
	}
	if !e.cfg.PlexWatchlist {
		return ErrPlexWatchlistOff
	}
	return nil
}

// LastPlexWatchlistRun is the last run's summary, or nil.
func (e *Engine) LastPlexWatchlistRun(ctx context.Context) *PlexWatchlistRun {
	v, _ := e.st.GetKV(ctx, plexWatchlistLastKV)
	if v == "" {
		return nil
	}
	var r PlexWatchlistRun
	if json.Unmarshal([]byte(v), &r) != nil {
		return nil
	}
	return &r
}

func (r PlexWatchlistRun) String() string {
	s := fmt.Sprintf("Plex watchlist: added %d, already there %d, not found %d", r.Added, r.Already, r.NotFound)
	if r.Failed > 0 {
		s += fmt.Sprintf(", %d failed", r.Failed)
	}
	if r.Left > 0 {
		s += fmt.Sprintf(", %d left for the next run", r.Left)
	}
	return s + "."
}

// StartPlexWatchlistPush runs the push now as a job. False when one is
// already running or the push is off.
func (e *Engine) StartPlexWatchlistPush() bool {
	if e.plexWatchlistReady() != nil {
		return false
	}
	return e.Jobs.Start(e.ctx, PlexWatchlistJob, func(ctx context.Context, report func(string)) error {
		_, err := e.PushWatchlistToPlex(ctx, report)
		return err
	})
}

// RunPlexWatchlistPush runs the push a couple of minutes after the
// watchlist changes, once a day, and every few minutes while titles are left
// over from a capped run.
func (e *Engine) RunPlexWatchlistPush(ctx context.Context) {
	if e.plexWatchlistReady() != nil {
		return
	}
	t := time.NewTicker(plexWatchlistCheck)
	defer t.Stop()
	stamp := e.st.WatchlistStamp(ctx)
	started := time.Now()
	var changed time.Time // when a change settles; zero when none is waiting
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		if s := e.st.WatchlistStamp(ctx); s != stamp {
			stamp, changed = s, now.Add(plexWatchlistDebounce)
		}
		due := started.Add(plexWatchlistDebounce) // first run after a start
		if r := e.LastPlexWatchlistRun(ctx); r != nil {
			every := plexWatchlistEvery
			if r.Left > 0 {
				every = plexWatchlistSoon
			}
			due = time.Unix(r.At, 0).Add(every)
		}
		if !changed.IsZero() && changed.Before(due) {
			due = changed
		}
		if now.Before(due) {
			continue
		}
		if e.StartPlexWatchlistPush() {
			changed = time.Time{}
		}
	}
}

// PushWatchlistToPlex adds the watchlist's titles that aren't on the owner's
// Plex watchlist yet. It never removes anything.
func (e *Engine) PushWatchlistToPlex(ctx context.Context, report func(string)) (PlexWatchlistRun, error) {
	res := PlexWatchlistRun{At: time.Now().Unix()}
	if err := e.plexWatchlistReady(); err != nil {
		return res, err
	}
	fail := func(err error) (PlexWatchlistRun, error) {
		res.Err = err.Error()
		e.savePlexWatchlistRun(ctx, res)
		return res, err
	}
	items, err := e.st.WatchlistForPlex(ctx)
	if err != nil {
		return res, err
	}
	d := plex.NewDiscover(e.plex.Token) // the owner's token, as Mark as watched
	d.DiscoverURL, d.MetadataURL, d.Every = plexDiscoverURL, plexMetadataURL, plexDiscoverEvery
	report("reading your Plex watchlist")
	on, err := d.WatchlistKeys(ctx)
	if err != nil {
		return fail(fmt.Errorf("couldn't read your Plex watchlist: %w", err))
	}
	for i, it := range items {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if res.Added >= plexWatchlistMaxAdds || d.Requests >= plexWatchlistMaxRequests {
			res.Left = len(items) - i
			break
		}
		name := it.Title
		if it.Year > 0 {
			name += " (" + strconv.Itoa(it.Year) + ")"
		}
		report(fmt.Sprintf("%d of %d: %s", i+1, len(items), name))
		key, err := e.plexWatchlistKey(ctx, d, it)
		if err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if errors.Is(err, plex.ErrUnauthorized) {
				return fail(errors.New("plex.tv refused the owner's token"))
			}
			res.Failed++
			continue
		}
		if key == "" {
			res.NotFound++
			if len(res.Missing) < plexWatchlistMissed {
				res.Missing = append(res.Missing, name)
			}
			continue
		}
		if on[key] {
			res.Already++
			continue
		}
		if v, _ := e.st.GetKV(ctx, plexWatchlistSentKV+key); v != "" {
			res.Already++ // added before and since removed in Plex: left that way
			continue
		}
		if err := d.AddToWatchlist(ctx, key); err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if errors.Is(err, plex.ErrUnauthorized) {
				return fail(errors.New("plex.tv refused the owner's token"))
			}
			res.Failed++
			continue
		}
		on[key] = true
		_ = e.st.SetKV(ctx, plexWatchlistSentKV+key, strconv.FormatInt(time.Now().Unix(), 10))
		res.Added++
	}
	e.savePlexWatchlistRun(ctx, res)
	e.log.Info("watchlist → plex", "added", res.Added, "already", res.Already, "not_found", res.NotFound,
		"failed", res.Failed, "left", res.Left)
	report(res.String())
	return res, nil
}

func (e *Engine) savePlexWatchlistRun(ctx context.Context, r PlexWatchlistRun) {
	if b, err := json.Marshal(r); err == nil {
		_ = e.st.SetKV(ctx, plexWatchlistLastKV, string(b))
	}
}

// plexWatchlistKey finds a watch item's Plex key, remembering the answer.
// "" means not found.
func (e *Engine) plexWatchlistKey(ctx context.Context, d *plex.Discover, it store.WatchItem) (string, error) {
	kv := plexWatchlistKeyKV + strconv.FormatInt(it.ID, 10)
	if v, _ := e.st.GetKV(ctx, kv); v != "" {
		if !strings.HasPrefix(v, "-") {
			return v, nil
		}
		at, _ := strconv.ParseInt(v[1:], 10, 64)
		if time.Since(time.Unix(at, 0)) < plexWatchlistNotFoundTTL {
			return "", nil
		}
	}
	m, err := d.Find(ctx, plex.Want{Kind: it.Kind, Title: it.Title, Year: it.Year, IMDB: it.IMDB, TMDB: it.TMDB, TVDB: it.TVDB})
	if err != nil {
		return "", err
	}
	if m == nil {
		_ = e.st.SetKV(ctx, kv, "-"+strconv.FormatInt(time.Now().Unix(), 10))
		return "", nil
	}
	_ = e.st.SetKV(ctx, kv, m.Key())
	return m.Key(), nil
}
