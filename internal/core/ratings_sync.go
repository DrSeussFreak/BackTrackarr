package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Ratings: Plex is the source of truth.
//
//   - A rating in Plex is copied here, and from here to every connected
//     service, whenever it differs from what is stored. Reading only.
//   - A rating given here goes to Plex at once (rate_plex.go).
//   - A title rated elsewhere but not in Plex can be given that rating in Plex.
//     That writes to Plex, so it only runs when a person confirms it, only on
//     the server owner's own account, and never replaces a rating Plex has.
//
// Movies and episodes are covered. Whole-show and season ratings have no
// single item here, so they are left as they are.

const (
	ratingSyncSource = "plex-sync"
	ratingSyncKey    = "ratings|last_sync"
	ratingSyncEvery  = 24 * time.Hour
)

// RatingSync is what the last sync found.
type RatingSync struct {
	At       int64    `json:"at"`
	Checked  int      `json:"checked"` // ratings read from Plex
	Copied   int      `json:"copied"`  // differed here, so Plex's was taken
	Problems []string `json:"problems,omitempty"`
}

func (e *Engine) LastRatingSync(ctx context.Context) *RatingSync {
	v, _ := e.st.GetKV(ctx, ratingSyncKey)
	if v == "" {
		return nil
	}
	var r RatingSync
	if json.Unmarshal([]byte(v), &r) != nil {
		return nil
	}
	return &r
}

// RunRatingSync copies Plex's ratings once a day. Ratings changed in Plex
// also arrive at once by webhook; this catches any that were missed.
//
// The first sync can change many ratings here and on other services, so it
// is never automatic: the daily run starts only after a person has pressed
// Sync ratings now once.
func (e *Engine) RunRatingSync(ctx context.Context) {
	wait := 20 * time.Minute
	if r := e.LastRatingSync(ctx); r != nil {
		wait = max(time.Until(time.Unix(r.At, 0).Add(ratingSyncEvery)), wait)
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if e.LastRatingSync(ctx) == nil {
			t.Reset(time.Hour)
			continue
		}
		e.Jobs.Start(ctx, "ratings ← plex", func(ctx context.Context, report func(string)) error {
			_, err := e.SyncRatings(ctx, report)
			return err
		})
		t.Reset(ratingSyncEvery)
	}
}

// SyncRatings reads every Plex user's movie and episode ratings and takes
// Plex's value wherever the one stored here differs. A changed rating is
// then sent to the connected services like any other rating.
func (e *Engine) SyncRatings(ctx context.Context, report func(string)) (string, error) {
	if e.plex == nil {
		return "", errors.New("Plex isn't connected")
	}
	secs, err := e.plex.Sections(ctx)
	if err != nil {
		return "", errors.New("couldn't reach Plex")
	}
	users, err := e.PlexUsers(ctx)
	if err != nil {
		return "", errors.New("couldn't read the Plex users")
	}
	res := RatingSync{At: time.Now().Unix()}
	for _, u := range users {
		for _, sec := range secs {
			typ := 0
			switch sec.Type {
			case "movie":
				typ = plex.TypeMovie
			case "show":
				typ = plex.TypeEpisode
			default:
				continue
			}
			private := e.IsPrivateSection(sec.Title, sec.Key)
			err := u.Client.SectionItems(ctx, sec.Key, typ, "userRating:desc", 200, func(page []json.RawMessage) error {
				for _, raw := range page {
					it, err := plex.ParseLibItem(raw)
					if err != nil {
						continue
					}
					if it.UserRating <= 0 {
						return errStop // sorted highest first: the rest are unrated
					}
					md := it.Metadata()
					var m model.Media
					var ok bool
					if err := retryBusy(ctx, func() (err error) {
						m, ok, err = e.Resolve(ctx, &md)
						return err
					}); err != nil {
						return err
					}
					if !ok {
						continue
					}
					res.Checked++
					rating := min(float64(it.UserRating), 10)
					if m.ID != 0 && (e.st.Rating(ctx, m.ID, u.Name) == rating || e.ratingWaits(ctx, u.Name, m.ID)) {
						continue
					}
					at := time.Now()
					if it.LastRatedAt > 0 {
						at = time.Unix(it.LastRatedAt, 0)
					}
					ev := model.Event{Action: model.ActRate, Media: m, User: u.Name, Owner: u.Owner, Rating: rating, At: at,
						Source: ratingSyncSource, Private: private}
					if err := retryBusy(ctx, func() error { return e.Ingest(ctx, ev, false) }); err != nil {
						return err
					}
					res.Copied++
				}
				report(fmt.Sprintf("%d ratings read, %d changed", res.Checked, res.Copied))
				return nil
			})
			if err != nil && !errors.Is(err, errStop) {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				// A shared user may not have access to every library.
				res.Problems = append(res.Problems, u.Name+" / "+sec.Title)
			}
		}
	}
	if b, err := json.Marshal(res); err == nil {
		_ = e.st.SetKV(context.WithoutCancel(ctx), ratingSyncKey, string(b))
	}
	msg := fmt.Sprintf("%d ratings read from Plex, %d updated here to match", res.Checked, res.Copied)
	if n := len(res.Problems); n > 0 {
		msg += fmt.Sprintf(", %d libraries couldn't be read", n)
	}
	return msg, nil
}

// ---------- filling ratings Plex doesn't have ----------

type ratingFill struct {
	key    string
	rating float64
	label  string
}

// RatingFillPlan is what Fill missing Plex ratings would do.
type RatingFillPlan struct {
	Owner    string
	Count    int
	Examples []string // the first few, "Title: 8"
	NotFound int      // rated here, but not in the Plex library
	Skipped  int      // Plex already has a rating: left alone
	items    []ratingFill
}

// plexKeyFor finds the Plex library item for something rated here.
func (e *Engine) plexKeyFor(ctx context.Context, m model.Media, shows map[string][]store.PlexEntry) string {
	if m.Kind == model.Movie {
		if hits, _ := e.st.PlexMovies(ctx, m.Title, m.Year); len(hits) > 0 {
			return hits[0].RatingKey
		}
		return ""
	}
	eps, ok := shows[m.ShowTitle]
	if !ok {
		eps, _ = e.st.PlexEpisodes(ctx, m.ShowTitle)
		shows[m.ShowTitle] = eps
	}
	for _, p := range eps {
		if p.Season == m.Season && p.Episode == m.Episode {
			return p.RatingKey
		}
	}
	return ""
}

// sameItem guards against a library key that now points at something else.
func sameItem(it *plex.LibItem, m model.Media) bool {
	if m.Kind == model.Movie {
		return it.Type == "movie" && strings.EqualFold(it.Title, m.Title)
	}
	return it.Type == "episode" && it.ParentIndex == m.Season && it.Index == m.Episode && strings.EqualFold(it.GrandparentTitle, m.ShowTitle)
}

// PlanRatingFill lists the owner's ratings that Plex doesn't have. It reads
// Plex's current state and changes nothing.
func (e *Engine) PlanRatingFill(ctx context.Context) (*RatingFillPlan, error) {
	owner := e.plexOwnerName(ctx)
	if owner == "" {
		return nil, errors.New("Plex isn't connected")
	}
	own, err := e.st.RatingsOf(ctx, owner)
	if err != nil {
		return nil, err
	}
	plan := &RatingFillPlan{Owner: owner}
	shows := map[string][]store.PlexEntry{}
	type cand struct {
		m      model.Media
		rating float64
	}
	byKey := map[string]cand{}
	var keys []string
	for _, r := range own {
		key := e.plexKeyFor(ctx, r.Media, shows)
		if key == "" {
			plan.NotFound++
			continue
		}
		if _, dup := byKey[key]; !dup {
			byKey[key] = cand{r.Media, r.Rating}
			keys = append(keys, key)
		}
	}
	for start := 0; start < len(keys); start += 50 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		raws, err := e.plex.MetadataRaw(ctx, keys[start:min(start+50, len(keys))])
		if err != nil {
			return nil, errors.New("couldn't reach Plex")
		}
		for _, raw := range raws {
			it, err := plex.ParseLibItem(raw)
			if err != nil {
				continue
			}
			c, ok := byKey[it.RatingKey]
			if !ok || !sameItem(it, c.m) {
				continue
			}
			if it.UserRating > 0 {
				plan.Skipped++
				continue
			}
			label := c.m.Display() + ": " + strconv.FormatFloat(c.rating, 'f', -1, 64)
			plan.items = append(plan.items, ratingFill{it.RatingKey, c.rating, label})
			if len(plan.Examples) < 15 {
				plan.Examples = append(plan.Examples, label)
			}
		}
	}
	plan.Count = len(plan.items)
	return plan, nil
}

// FillPlexRatings gives Plex the owner's ratings for titles Plex has no
// rating for. The plan is made again first, so it acts on Plex's state now.
func (e *Engine) FillPlexRatings(ctx context.Context, report func(string)) (string, error) {
	plan, err := e.PlanRatingFill(ctx)
	if err != nil {
		return "", err
	}
	done, failed := 0, 0
	for i, it := range plan.items {
		if ctx.Err() != nil {
			break
		}
		if i%10 == 0 {
			report(fmt.Sprintf("rating %d of %d in Plex", i+1, len(plan.items)))
		}
		if err := e.plex.FillRating(ctx, it.key, it.rating); err != nil {
			failed++
			continue
		}
		done++
	}
	msg := fmt.Sprintf("%d ratings added to Plex", done)
	if failed > 0 {
		return msg, fmt.Errorf("%s, %d failed", msg, failed)
	}
	return msg, nil
}

// RatingFromPlex copies one title's Plex rating here at once, for a Plex app
// (Frontarr) that was just used to rate it. As the daily sync, it only reads
// Plex.
func (e *Engine) RatingFromPlex(ctx context.Context, user, ratingKey string) error {
	users, err := e.PlexUsers(ctx)
	if err != nil {
		return err
	}
	flat := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	for name, u := range e.plexByName(ctx, users) {
		if flat(name) != flat(user) {
			continue
		}
		raws, err := u.Client.MetadataRaw(ctx, []string{ratingKey})
		if err != nil || len(raws) == 0 {
			return err
		}
		it, err := plex.ParseLibItem(raws[0])
		if err != nil {
			return err
		}
		md := it.Metadata()
		m, ok, err := e.Resolve(ctx, &md)
		if err != nil || !ok {
			return err
		}
		rating := min(max(float64(it.UserRating), 0), 10) // 0: just cleared there
		if m.ID != 0 && (e.st.Rating(ctx, m.ID, u.Name) == rating || e.ratingWaits(ctx, u.Name, m.ID)) {
			return nil
		}
		at := time.Now()
		if it.LastRatedAt > 0 {
			at = time.Unix(it.LastRatedAt, 0)
		}
		private := e.IsPrivateSection(it.LibrarySectionTitle, it.LibrarySectionID.String())
		return e.Ingest(ctx, model.Event{Action: model.ActRate, Media: m, User: u.Name, Owner: u.Owner, Rating: rating, At: at,
			Source: ratingSyncSource, Private: private}, false)
	}
	return nil
}
