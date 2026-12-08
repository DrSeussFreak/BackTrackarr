package sinks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Anime services track a show as one entry per season, counted in episodes,
// and know nothing of TMDB or TVDB ids. A title is matched by name through
// AniList's public search, which also gives the MyAnimeList id, so both
// services share one lookup. Only an exact match of one of AniList's titles
// counts, so a show that isn't anime is simply skipped. Matches, and misses,
// are remembered for 30 days.

var aniListAPI = "https://graphql.anilist.co" // a var so tests can use a local server

// AnimeMatch is a title's entry on AniList and MyAnimeList.
type AnimeMatch struct {
	AniList  int `json:"anilist"`
	MAL      int `json:"mal"`
	Episodes int `json:"episodes"` // 0 when unknown (still airing)
	At       int64
}

const animeCacheFor = 30 * 24 * time.Hour

// gql runs one AniList GraphQL request. token may be empty for public data.
func gql(ctx context.Context, base, token, query string, vars M, out any) error {
	h := map[string]string{}
	if token != "" {
		h["Authorization"] = "Bearer " + token
	}
	var res struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Status  int    `json:"status"`
		} `json:"errors"`
	}
	if err := doJSON(ctx, "POST", base, h, M{"query": query, "variables": vars}, &res); err != nil {
		return err
	}
	if len(res.Errors) > 0 && len(res.Data) == 0 || string(res.Data) == "null" {
		msg := "AniList refused the request"
		if len(res.Errors) > 0 {
			msg += ": " + res.Errors[0].Message
		}
		return Permanent(errors.New(msg))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(res.Data, out)
}

// animeKey is the title being looked for: an episode's show and season, or a
// movie's title and year.
func animeKey(m model.Media) (search string, names []string, format string, year int) {
	if m.Kind == model.Movie {
		return m.Title, []string{m.Title}, "MOVIE", m.Year
	}
	t := m.ShowTitle
	if m.Season <= 1 {
		// The year, when known, keeps a same-named show that isn't anime
		// from matching.
		return t, []string{t}, "", m.Year
	}
	n := m.Season
	return fmt.Sprintf("%s season %d", t, n), []string{
		fmt.Sprintf("%s Season %d", t, n), fmt.Sprintf("%s %d", t, n),
		fmt.Sprintf("%s %s Season", t, ordinal(n)), fmt.Sprintf("%s: %s Season", t, ordinal(n)),
		fmt.Sprintf("%s Part %d", t, n),
	}, "", 0
}

func ordinal(n int) string {
	suf := "th"
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		suf = "st"
	case n%10 == 2:
		suf = "nd"
	case n%10 == 3:
		suf = "rd"
	}
	return fmt.Sprintf("%d%s", n, suf)
}

// fold keeps letters and digits, lower case, so punctuation and spacing
// differences don't stop a match.
func fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

const animeSearch = `query ($search: String, $format: MediaFormat) {
  Page(perPage: 10) {
    media(search: $search, type: ANIME, format: $format) {
      id idMal episodes format seasonYear
      title { romaji english native }
      synonyms
    }
  }
}`

// matchAnime finds a movie or an episode's season on AniList. A nil match
// with no error means it isn't anime, or isn't on AniList.
func matchAnime(ctx context.Context, st *store.Store, base string, m model.Media) (*AnimeMatch, error) {
	if m.Kind != model.Movie && m.Kind != model.Episode {
		return nil, nil
	}
	search, names, format, year := animeKey(m)
	if strings.TrimSpace(search) == "" {
		return nil, nil
	}
	ck := "anime|match|" + fold(search) + "|" + format + "|" + fmt.Sprint(year)
	if st != nil {
		if v, _ := st.GetKV(ctx, ck); v != "" {
			var hit AnimeMatch
			if json.Unmarshal([]byte(v), &hit) == nil && time.Since(time.Unix(hit.At, 0)) < animeCacheFor {
				if hit.AniList == 0 {
					return nil, nil
				}
				return &hit, nil
			}
		}
	}
	vars := M{"search": search}
	if format != "" {
		vars["format"] = format
	}
	var res struct {
		Page struct {
			Media []struct {
				ID         int      `json:"id"`
				IDMal      int      `json:"idMal"`
				Episodes   int      `json:"episodes"`
				SeasonYear int      `json:"seasonYear"`
				Title      M        `json:"title"`
				Synonyms   []string `json:"synonyms"`
			} `json:"media"`
		} `json:"Page"`
	}
	if err := gql(ctx, base, "", animeSearch, vars, &res); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, n := range names {
		want[fold(n)] = true
	}
	hit := AnimeMatch{At: time.Now().Unix()}
	for _, md := range res.Page.Media {
		if year > 0 && md.SeasonYear > 0 && (md.SeasonYear < year-1 || md.SeasonYear > year+1) {
			continue
		}
		titles := append([]string{}, md.Synonyms...)
		for _, v := range md.Title {
			if s, ok := v.(string); ok {
				titles = append(titles, s)
			}
		}
		for _, t := range titles {
			if want[fold(t)] {
				hit = AnimeMatch{AniList: md.ID, MAL: md.IDMal, Episodes: md.Episodes, At: hit.At}
				break
			}
		}
		if hit.AniList != 0 {
			break
		}
	}
	if st != nil {
		b, _ := json.Marshal(hit)
		_ = st.SetKV(ctx, ck, string(b))
	}
	if hit.AniList == 0 {
		return nil, nil
	}
	return &hit, nil
}

// animeEpisode is how far an event's play reaches: the episode number, or 1
// for a movie.
func animeEpisode(m model.Media) int {
	if m.Kind == model.Movie {
		return 1
	}
	return m.Episode
}

// animeCanSend: a movie or a numbered episode with a name to search by.
func animeCanSend(m model.Media) bool {
	switch m.Kind {
	case model.Movie:
		return strings.TrimSpace(m.Title) != ""
	case model.Episode:
		return strings.TrimSpace(m.ShowTitle) != "" && m.Episode > 0
	}
	return false
}

// newestPerEntry keeps, for each anime entry, the play reaching furthest, so
// a batch of history needs one update per entry.
type animePlay struct {
	match *AnimeMatch
	ep    int
	at    time.Time
	movie bool
}

func animeBatch(ctx context.Context, st *store.Store, base string, evs []model.Event) ([]animePlay, error) {
	best := map[int]*animePlay{}
	var order []int
	for _, ev := range evs {
		if !animeCanSend(ev.Media) {
			continue
		}
		hit, err := matchAnime(ctx, st, base, ev.Media)
		if err != nil {
			return nil, err
		}
		if hit == nil {
			continue
		}
		p := animePlay{match: hit, ep: animeEpisode(ev.Media), at: ev.At, movie: ev.Media.Kind == model.Movie}
		cur, ok := best[hit.AniList]
		if !ok {
			order = append(order, hit.AniList)
			best[hit.AniList] = &p
			continue
		}
		if p.ep > cur.ep || p.ep == cur.ep && p.at.After(cur.at) {
			*cur = p
		}
	}
	out := make([]animePlay, 0, len(order))
	for _, id := range order {
		out = append(out, *best[id])
	}
	return out, nil
}

// finished reports whether watching up to ep completes the entry.
func (p animePlay) finished() bool {
	return p.movie || p.match.Episodes > 0 && p.ep >= p.match.Episodes
}
