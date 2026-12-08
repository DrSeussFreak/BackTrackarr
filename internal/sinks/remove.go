package sinks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Removing plays from services' watch history, for plays removed here.

// traktSlack is how far apart a play here and one on Trakt may be and still
// be the same play. It matches the window BackTrackarr itself uses to treat
// two plays as one, because Trakt's time for a scrobble can be a little
// different from Plex's.
const traktSlack = 3 * time.Hour

// RemoveHistory takes these plays off Trakt. Trakt's /sync/history/remove
// removes every play of a movie or episode when given the item, so to remove
// only the plays removed here it is sent their history ids instead. Those are
// found by reading the Trakt history around each play's time and matching the
// title. A play Trakt doesn't have is simply not there to remove.
func (t *Trakt) RemoveHistory(ctx context.Context, evs []model.Event) error {
	if len(evs) == 0 {
		return nil
	}
	h, err := t.headers(ctx)
	if err != nil {
		return err
	}
	sorted := append([]model.Event(nil), evs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })

	// Plays close together are looked up with one read of the history.
	type window struct {
		from, to time.Time
		evs      []model.Event
	}
	var wins []*window
	for _, ev := range sorted {
		from, to := ev.At.Add(-traktSlack), ev.At.Add(traktSlack)
		if n := len(wins); n > 0 && !from.After(wins[n-1].to) {
			wins[n-1].to = to
			wins[n-1].evs = append(wins[n-1].evs, ev)
			continue
		}
		wins = append(wins, &window{from: from, to: to, evs: []model.Event{ev}})
	}

	seen := map[int64]bool{}
	ids := []int64{}
	for _, w := range wins {
		for page := 1; ; page++ {
			u := fmt.Sprintf("%s/sync/history?page=%d&limit=100&start_at=%s&end_at=%s", traktAPI, page,
				url.QueryEscape(rfc3339(w.from)), url.QueryEscape(rfc3339(w.to)))
			res, err := do(ctx, "GET", u, h, nil)
			if err != nil {
				return err
			}
			var items []traktHistoryItem
			if err := json.Unmarshal(res.Body, &items); err != nil {
				return fmt.Errorf("decode trakt history: %w", err)
			}
			for _, it := range items {
				if it.ID == 0 || seen[it.ID] {
					continue
				}
				for _, ev := range w.evs {
					d := it.WatchedAt.Sub(ev.At)
					if d < -traktSlack || d > traktSlack || !traktSame(it, ev.Media) {
						continue
					}
					seen[it.ID] = true
					ids = append(ids, it.ID)
					break
				}
			}
			pages, _ := strconv.Atoi(res.Header.Get("X-Pagination-Page-Count"))
			if len(items) == 0 || page >= pages {
				break
			}
			if err := sleep(ctx, 350*time.Millisecond); err != nil {
				return err
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return doJSON(ctx, "POST", traktAPI+"/sync/history/remove", h, M{"ids": ids}, nil)
}

// traktSame reports whether a Trakt history entry is this movie or episode.
func traktSame(it traktHistoryItem, m model.Media) bool {
	switch m.Kind {
	case model.Movie:
		return it.Movie != nil && sameIDs(it.Movie.IDs, m.IDs)
	case model.Episode:
		if it.Episode == nil {
			return false
		}
		if it.Show != nil && sameIDs(it.Show.IDs, m.ShowIDs) {
			return it.Episode.Season == m.Season && it.Episode.Number == m.Episode
		}
		return sameIDs(it.Episode.IDs, m.IDs)
	}
	return false
}

// sameIDs reports whether two sets of ids share one that is set in both.
func sameIDs(a, b model.IDs) bool {
	return (a.Trakt != 0 && a.Trakt == b.Trakt) || (a.TMDB != 0 && a.TMDB == b.TMDB) ||
		(a.IMDB != "" && a.IMDB == b.IMDB) || (a.TVDB != 0 && a.TVDB == b.TVDB)
}

// RemoveHistory takes these titles off Simkl. Simkl keeps whether something
// was watched (and when, last), not a list of separate plays, so its
// /sync/history/remove works on whole movies and episodes: there is no way
// to remove one dated play. The engine therefore only sends an item here
// once the person has no play of it left in BackTrackarr (see
// RemovesWholeItem).
func (s *Simkl) RemoveHistory(ctx context.Context, evs []model.Event) error {
	h, err := s.headers(ctx)
	if err != nil {
		return err
	}
	movies, shows := []M{}, []M{}
	for _, ev := range evs {
		m := ev.Media
		switch {
		case m.Kind == model.Movie && !m.IDs.Empty():
			movies = append(movies, M{"title": m.Title, "year": m.Year, "ids": simklIDs(m.IDs)})
		case m.Kind == model.Episode && !m.ShowIDs.Empty():
			shows = append(shows, M{"title": m.ShowTitle, "ids": simklIDs(m.ShowIDs),
				"seasons": []M{{"number": m.Season, "episodes": []M{{"number": m.Episode}}}}})
		}
	}
	if len(movies)+len(shows) == 0 {
		return nil
	}
	return doJSON(ctx, "POST", s.url("/sync/history/remove"), h, M{"movies": movies, "shows": shows}, nil)
}

// RemovesWholeItem is true: Simkl can't remove a single play.
func (s *Simkl) RemovesWholeItem() bool { return true }

// RemoveHistory tells the webhook which plays were removed, in the same
// shape as a history batch: {"event":"removed","items":[...]}.
func (w *Webhook) RemoveHistory(ctx context.Context, evs []model.Event) error {
	for i := range evs {
		evs[i].Raw = nil
	}
	return withoutURL(doJSON(ctx, "POST", w.URL, nil, M{"event": "removed", "items": evs}, nil))
}
