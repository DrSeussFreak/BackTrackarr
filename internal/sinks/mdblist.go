package sinks

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// ---------- MDBList (https://api.mdblist.com/docs/) ----------

// MDBList sends finished plays to MDBList's watch history, ratings to its
// ratings, and takes removed plays back off. Its sync API takes the same
// shapes as Trakt's: movies and shows with ids, episodes nested in seasons.
// The key goes in the apikey query parameter, so errors never quote a URL.
type MDBList struct {
	BaseURL string
	Key     string
}

func (d *MDBList) Name() string                   { return "mdblist" }
func (d *MDBList) Label() string                  { return "MDBList" }
func (d *MDBList) Kind() string                   { return "mdblist" }
func (d *MDBList) Configured() bool               { return d.Key != "" }
func (d *MDBList) Ready(ctx context.Context) bool { return d.Configured() }

// mdblistSlack is MDBList's own window: two plays of one title less than 12
// hours apart are kept as one play there.
const mdblistSlack = 12 * time.Hour

// CanSend reports whether MDBList could identify this title. An episode is
// found through its show's ids and its season and episode numbers.
func (d *MDBList) CanSend(m model.Media) bool {
	switch m.Kind {
	case model.Movie:
		return len(m.IDs.Strings()) > 0
	case model.Episode:
		return len(m.ShowIDs.Strings()) > 0 || m.IDs.TMDB != 0 || m.IDs.TVDB != 0
	}
	return false
}

func (d *MDBList) url(path string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("apikey", d.Key)
	return d.BaseURL + path + "?" + q.Encode()
}

// call sends one request. Errors never include the address, which holds the key.
func (d *MDBList) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	return withoutURL(doJSON(ctx, method, d.url(path, q), nil, body, out))
}

func mdbIDs(i model.IDs) M {
	m := M{}
	if i.IMDB != "" {
		m["imdb"] = i.IMDB
	}
	if i.TMDB != 0 {
		m["tmdb"] = i.TMDB
	}
	if i.TVDB != 0 {
		m["tvdb"] = i.TVDB
	}
	if i.Trakt != 0 {
		m["trakt"] = i.Trakt
	}
	return m
}

// mdbBody groups items as MDBList's sync endpoints want them. extra adds
// fields such as watched_at or rating to each movie or episode.
func mdbBody(evs []model.Event, extra func(model.Event) M) M {
	movies, shows, episodes := []M{}, []M{}, []M{}
	showAt := map[string]int{}
	for _, ev := range evs {
		m := ev.Media
		item := extra(ev)
		switch m.Kind {
		case model.Movie:
			item["ids"] = mdbIDs(m.IDs)
			movies = append(movies, item)
		case model.Episode:
			if len(m.ShowIDs.Strings()) == 0 {
				// No show ids: send the episode by its own id.
				ids := M{}
				if m.IDs.TMDB != 0 {
					ids["tmdb"] = m.IDs.TMDB
				}
				if m.IDs.TVDB != 0 {
					ids["tvdb"] = m.IDs.TVDB
				}
				item["ids"] = ids
				episodes = append(episodes, item)
				continue
			}
			item["number"] = m.Episode
			key := fmt.Sprint(m.ShowIDs)
			i, ok := showAt[key]
			if !ok {
				i = len(shows)
				showAt[key] = i
				shows = append(shows, M{"ids": mdbIDs(m.ShowIDs), "seasons": []M{}})
			}
			seasons := shows[i]["seasons"].([]M)
			found := false
			for _, s := range seasons {
				if s["number"] == m.Season {
					s["episodes"] = append(s["episodes"].([]M), item)
					found = true
					break
				}
			}
			if !found {
				seasons = append(seasons, M{"number": m.Season, "episodes": []M{item}})
			}
			shows[i]["seasons"] = seasons
		}
	}
	return M{"movies": movies, "shows": shows, "episodes": episodes}
}

func (d *MDBList) Send(ctx context.Context, ev model.Event) error {
	switch ev.Action {
	case model.ActWatched:
		return d.SendHistory(ctx, []model.Event{ev})
	case model.ActRate:
		r := math.Round(ev.Rating*2) / 2 // 1 to 10 in half steps
		if r < 1 {
			return nil
		}
		r = math.Min(r, 10)
		return d.call(ctx, "POST", "/sync/ratings", nil, mdbBody([]model.Event{ev}, func(e model.Event) M {
			return M{"rating": r, "rated_at": rfc3339(e.At)}
		}), nil)
	}
	return nil // live start/pause/stop aren't plays
}

// SendHistory adds these plays with their real times. MDBList keeps one play
// per title per 12 hours and skips a repeat that carries the same time, so a
// retry doesn't add duplicates.
func (d *MDBList) SendHistory(ctx context.Context, evs []model.Event) error {
	if len(evs) == 0 {
		return nil
	}
	return d.call(ctx, "POST", "/sync/watched", nil, mdbBody(evs, func(e model.Event) M {
		return M{"watched_at": rfc3339(e.At)}
	}), nil)
}

type mdbPlays struct {
	Plays []struct {
		PlayID    int64     `json:"play_id"`
		WatchedAt time.Time `json:"watched_at"`
		SeasonNum int       `json:"season_num"`
		EpNum     int       `json:"episode_num"`
	} `json:"plays"`
}

// RemoveHistory takes only these plays off MDBList. Each title's plays are
// read (GET /sync/history/{type}/tmdb/{id}), the ones within MDBList's
// 12-hour window of a removed play are picked, and they are removed by play
// id. Titles without a TMDB id can't be looked up and are left alone.
func (d *MDBList) RemoveHistory(ctx context.Context, evs []model.Event) error {
	type key struct {
		kind string
		id   int
	}
	groups := map[key][]model.Event{}
	var order []key
	for _, ev := range evs {
		k := key{"movie", ev.Media.IDs.TMDB}
		if ev.Media.Kind == model.Episode {
			k = key{"show", ev.Media.ShowIDs.TMDB}
		}
		if k.id == 0 {
			continue
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], ev)
	}
	seen := map[int64]bool{}
	ids := []int64{}
	for _, k := range order {
		var res mdbPlays
		err := d.call(ctx, "GET", "/sync/history/"+k.kind+"/tmdb/"+strconv.Itoa(k.id), nil, nil, &res)
		if StatusOf(err) == 404 {
			continue // MDBList doesn't have it
		}
		if err != nil {
			return err
		}
		for _, p := range res.Plays {
			if seen[p.PlayID] {
				continue
			}
			for _, ev := range groups[k] {
				diff := p.WatchedAt.Sub(ev.At)
				if diff < -mdblistSlack || diff > mdblistSlack {
					continue
				}
				if k.kind == "show" && (p.SeasonNum != ev.Media.Season || p.EpNum != ev.Media.Episode) {
					continue
				}
				seen[p.PlayID] = true
				ids = append(ids, p.PlayID)
				break
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return d.call(ctx, "POST", "/sync/watched/plays/remove", nil, M{"play_ids": ids}, nil)
}

// MDBListItem is one title on an MDBList watchlist or list.
type MDBListItem struct {
	Title     string          `json:"title"`
	MediaType string          `json:"mediatype"`
	Year      int             `json:"release_year"`
	IMDB      string          `json:"imdb_id"`
	IDs       json.RawMessage `json:"ids,omitempty"`
	Raw       json.RawMessage `json:"-"`
}

type mdbItems struct {
	Movies     []json.RawMessage `json:"movies"`
	Shows      []json.RawMessage `json:"shows"`
	Pagination struct {
		NextCursor *string `json:"next_cursor"`
	} `json:"pagination"`
}

// MDBListList is one of your own lists.
type MDBListList struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Slug  string `json:"slug"`
	Items int    `json:"items"`
}

// Watchlist reads every title on your MDBList watchlist.
func (d *MDBList) Watchlist(ctx context.Context) ([]MDBListItem, error) {
	return d.items(ctx, "/watchlist/items")
}

// Lists reads your own lists (GET /lists/user).
func (d *MDBList) Lists(ctx context.Context) ([]MDBListList, error) {
	var out []MDBListList
	err := d.call(ctx, "GET", "/lists/user", nil, nil, &out)
	return out, err
}

// ListItems reads every title on one of your lists.
func (d *MDBList) ListItems(ctx context.Context, id int) ([]MDBListItem, error) {
	return d.items(ctx, "/lists/"+strconv.Itoa(id)+"/items")
}

// items pages through a watchlist or list with MDBList's cursor.
func (d *MDBList) items(ctx context.Context, path string) ([]MDBListItem, error) {
	var out []MDBListItem
	cursor := ""
	for page := 0; page < 100; page++ { // 100,000 titles at most
		q := url.Values{"limit": {"1000"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var res mdbItems
		if err := d.call(ctx, "GET", path, q, nil, &res); err != nil {
			return out, err
		}
		for _, raw := range append(res.Movies, res.Shows...) {
			var it MDBListItem
			if json.Unmarshal(raw, &it) == nil {
				it.Raw = raw
				out = append(out, it)
			}
		}
		if res.Pagination.NextCursor == nil || *res.Pagination.NextCursor == "" || *res.Pagination.NextCursor == cursor {
			return out, nil
		}
		cursor = *res.Pagination.NextCursor
	}
	return out, nil
}
