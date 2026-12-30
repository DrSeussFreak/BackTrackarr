package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// A rating given in BackTrackarr goes to Plex at once, on the account of the
// person who gave it. When Plex doesn't answer, the rating waits here and is
// sent as soon as it does. Only the newest rating of a title is kept waiting,
// and one made in Plex since then wins.

const plexRatingsKey = "ratings|for_plex"

var (
	rateBudget  = 5 * time.Second  // what a person waits for Plex to take it
	rateRetry   = 30 * time.Second // between tries while something waits
	rateKeepFor = 30 * 24 * time.Hour
)

// What became of a rating on its way to Plex.
const (
	PlexTook    = "now"     // Plex has it
	PlexLater   = "later"   // Plex didn't answer; it is sent when it does
	PlexMissing = "missing" // the title isn't in Plex
)

var errNotInPlex = errors.New("not in Plex")

type waitingRating struct {
	User   string  `json:"user"`
	Media  int64   `json:"media"`
	Rating float64 `json:"rating"` // 0 clears it
	At     int64   `json:"at"`
}

func (w waitingRating) id() string { return fmt.Sprintf("%s|%d", strings.ToLower(w.User), w.Media) }

type plexRatings struct {
	mu      sync.Mutex // the list below
	loaded  bool
	waiting map[string]waitingRating
	send    sync.Mutex // one at a time, so an older rating can't land last
	wake    chan struct{}
}

// OnPlexRating is told when a person's rating of a title changed in Plex, so
// Frontarr can show it now. Set once, before the engine starts.
func (e *Engine) OnPlexRating(f func(user string, owner bool, ratingKey string)) { e.ratedInPlex = f }

func (e *Engine) saidRated(user string, owner bool, key string) {
	if e.ratedInPlex != nil && key != "" {
		e.ratedInPlex(user, owner, key)
	}
}

// loadRatings needs mu.
func (e *Engine) loadRatings(ctx context.Context) {
	r := &e.rates
	if r.loaded {
		return
	}
	v, err := e.st.GetKV(ctx, plexRatingsKey)
	if err != nil {
		return // tried again next time
	}
	if r.waiting == nil {
		r.waiting = map[string]waitingRating{}
	}
	if v != "" {
		_ = json.Unmarshal([]byte(v), &r.waiting)
	}
	r.loaded = true
}

// saveRatings needs mu.
func (e *Engine) saveRatings(ctx context.Context) {
	b, err := json.Marshal(e.rates.waiting)
	if err == nil {
		err = e.st.SetKV(context.WithoutCancel(ctx), plexRatingsKey, string(b))
	}
	if err != nil {
		e.log.Warn("couldn't keep the ratings waiting for Plex", "err", err)
	}
}

func (e *Engine) dropRating(ctx context.Context, w waitingRating) {
	e.rates.mu.Lock()
	defer e.rates.mu.Unlock()
	if e.rates.waiting[w.id()] == w { // not changed again meanwhile
		delete(e.rates.waiting, w.id())
		e.saveRatings(ctx)
	}
}

func (e *Engine) waitingRatings(ctx context.Context) []waitingRating {
	e.rates.mu.Lock()
	defer e.rates.mu.Unlock()
	e.loadRatings(ctx)
	out := make([]waitingRating, 0, len(e.rates.waiting))
	for _, w := range e.rates.waiting {
		out = append(out, w)
	}
	return out
}

// ratingWaits says whether a newer rating than Plex's is still on its way
// there, so reading Plex must not undo it.
func (e *Engine) ratingWaits(ctx context.Context, user string, mediaID int64) bool {
	e.rates.mu.Lock()
	defer e.rates.mu.Unlock()
	e.loadRatings(ctx)
	for _, name := range []string{user, e.st.Aliases(ctx)[strings.ToLower(user)]} { // it waits under the name kept here
		if _, ok := e.rates.waiting[waitingRating{User: name, Media: mediaID}.id()]; ok {
			return true
		}
	}
	return false
}

func (e *Engine) plexUserNamed(ctx context.Context, name string) (PlexUser, bool, error) {
	users, err := e.PlexUsers(ctx)
	if err != nil {
		return PlexUser{}, false, err
	}
	u, ok := e.plexByName(ctx, users)[strings.ToLower(name)]
	return u, ok, nil
}

// IsPlexOwner says whether name is the Plex server's owner.
func (e *Engine) IsPlexOwner(ctx context.Context, name string) bool {
	owner := e.plexOwnerName(ctx)
	return owner != "" && strings.EqualFold(owner, name)
}

// RateInPlex sends a rating just saved here to that person's Plex account
// (0 clears it) and says what became of it; "" means there is no Plex, or no
// sign-in for that person. The caller makes sure the person rated it
// themselves: nobody's Plex account is changed by someone else.
func (e *Engine) RateInPlex(ctx context.Context, mediaID int64, user string, rating float64) string {
	if e.plex == nil || user == "" {
		return ""
	}
	w := waitingRating{User: user, Media: mediaID, Rating: rating, At: time.Now().Unix()}
	e.rates.mu.Lock()
	e.loadRatings(ctx)
	if e.rates.waiting == nil {
		e.rates.waiting = map[string]waitingRating{}
	}
	e.rates.waiting[w.id()] = w
	e.saveRatings(ctx) // kept first, so a restart can't lose it
	e.rates.mu.Unlock()

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rateBudget)
	defer cancel()
	known, err := e.sendRating(sctx, w)
	switch {
	case !known && err == nil:
		return ""
	case err == nil:
		return PlexTook
	case errors.Is(err, errNotInPlex):
		return PlexMissing
	}
	e.log.Warn("Plex didn't take a rating; it is sent again soon", "err", err)
	e.wakeRatings()
	return PlexLater
}

func (e *Engine) wakeRatings() {
	select {
	case e.rates.wake <- struct{}{}:
	default:
	}
}

// sendRating gives Plex one waiting rating, in every library that has the
// title. known is false when Plex has no sign-in here for that person.
func (e *Engine) sendRating(ctx context.Context, w waitingRating) (known bool, err error) {
	e.rates.send.Lock()
	defer e.rates.send.Unlock()
	e.rates.mu.Lock()
	still := e.rates.waiting[w.id()] == w
	e.rates.mu.Unlock()
	if !still { // sent, or replaced by a newer one, while this waited its turn
		return true, nil
	}
	u, known, err := e.plexUserNamed(ctx, w.User)
	if err != nil {
		return true, err
	}
	if !known {
		e.dropRating(ctx, w)
		return false, nil
	}
	m, err := e.st.GetMedia(ctx, w.Media)
	if err != nil {
		if ctx.Err() == nil { // removed here since
			e.dropRating(ctx, w)
		}
		return true, err
	}
	items, err := e.plexCopies(ctx, u.Client, m)
	if err != nil {
		return true, err
	}
	if len(items) == 0 {
		e.dropRating(ctx, w)
		return true, errNotInPlex
	}
	newer := ""
	for _, it := range items {
		if max(float64(it.UserRating), 0) == w.Rating {
			continue // there already
		}
		// Rated in Plex while this one waited: that is newer, so it wins.
		// Not looked at right away, when the two clocks could disagree.
		if at := time.Unix(w.At, 0); time.Since(at) > time.Minute && it.LastRatedAt > at.Add(30*time.Second).Unix() {
			newer = it.RatingKey
			continue
		}
		give := w.Rating
		if give == 0 {
			give = -1 // Plex's word for no rating
		}
		if err := u.Client.SetRating(ctx, it.RatingKey, give); err != nil {
			return true, err
		}
	}
	e.dropRating(ctx, w)
	if newer != "" {
		return true, e.RatingFromPlex(ctx, u.Name, newer)
	}
	for _, it := range items {
		e.saidRated(u.Name, u.Owner, it.RatingKey)
	}
	return true, nil
}

// plexCopies are the library items that are this film or episode, as Plex
// has them now for one person. A title can be in more than one library.
func (e *Engine) plexCopies(ctx context.Context, c *plex.Client, m model.Media) ([]*plex.LibItem, error) {
	find := func() (keys []string) {
		if m.Kind == model.Movie {
			hits, _ := e.st.PlexMovies(ctx, m.Title, m.Year)
			for _, h := range hits {
				keys = append(keys, h.RatingKey)
			}
			return keys
		}
		eps, _ := e.st.PlexEpisodes(ctx, m.ShowTitle)
		for _, p := range eps {
			if p.Season == m.Season && p.Episode == m.Episode {
				keys = append(keys, p.RatingKey)
			}
		}
		return keys
	}
	keys := find()
	if len(keys) == 0 { // added a moment ago
		typ, title := "movie", m.Title
		if m.Kind == model.Episode {
			typ, title = "show", m.ShowTitle
		}
		if e.lookInPlex(ctx, typ, title) {
			keys = find()
		}
	}
	if len(keys) == 0 {
		return nil, ctx.Err()
	}
	raws, err := c.MetadataRaw(ctx, keys)
	if errors.Is(err, plex.ErrNotFound) { // gone, or in a library that isn't shared with them
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*plex.LibItem
	for _, raw := range raws {
		it, err := plex.ParseLibItem(raw)
		if err != nil || !sameItem(it, m) {
			continue
		}
		if m.Kind == model.Movie && m.Year != 0 && it.Year != 0 && m.Year != it.Year {
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

// RunPlexRatings sends what waits for Plex: at the start, soon after Plex
// didn't answer, and as soon as the live connection is back.
func (e *Engine) RunPlexRatings(ctx context.Context) {
	for ctx.Err() == nil {
		left := e.sendWaiting(ctx)
		var again <-chan time.Time
		if left {
			again = time.After(rateRetry)
		}
		select {
		case <-ctx.Done():
			return
		case <-e.rates.wake:
			if left || len(e.waitingRatings(ctx)) == 0 {
				continue
			}
			// Plex just failed to answer; give it a moment.
			select {
			case <-ctx.Done():
				return
			case <-time.After(min(rateRetry, 5*time.Second)):
			}
		case <-again:
		}
	}
}

func (e *Engine) sendWaiting(ctx context.Context) (left bool) {
	for _, w := range e.waitingRatings(ctx) {
		if time.Since(time.Unix(w.At, 0)) > rateKeepFor {
			e.log.Warn("gave up sending a rating Plex wouldn't take for 30 days", "media", w.Media)
			e.dropRating(ctx, w)
			continue
		}
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		_, err := e.sendRating(c, w)
		cancel()
		if err != nil && !errors.Is(err, errNotInPlex) {
			left = true
		}
	}
	return left
}
