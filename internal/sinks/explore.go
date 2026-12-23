package sinks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Explore: what is trending, popular and coming on Trakt, Simkl, AniList and
// MyAnimeList, and a search of each. Everything here is public data read
// with the app's own client id; no one's account is touched and nothing is
// written.

// ExploreItem is one title from a service's list.
type ExploreItem struct {
	Source   string  `json:"source"`
	Kind     string  `json:"kind"` // movie or show
	Title    string  `json:"title"`
	Year     int     `json:"year,omitempty"`
	IMDB     string  `json:"imdb,omitempty"`
	TMDB     int     `json:"tmdb,omitempty"`
	TVDB     int     `json:"tvdb,omitempty"`
	Trakt    int     `json:"trakt,omitempty"`
	Simkl    int     `json:"simkl,omitempty"`
	AniList  int     `json:"anilist,omitempty"`
	MAL      int     `json:"mal,omitempty"`
	Plex     string  `json:"plex,omitempty"` // Plex's online key
	Poster   string  `json:"poster,omitempty"`
	Overview string  `json:"overview,omitempty"`
	Score    float64 `json:"score,omitempty"` // the service's own, out of 10
	Votes    int     `json:"votes,omitempty"`
	Note     string  `json:"note,omitempty"` // "1,204 watching now"
	Link     string  `json:"link,omitempty"`
}

// ExploreList is one list a service offers.
type ExploreList struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Kinds []string `json:"kinds"` // movie, show
}

// Explorer reads the services' public lists.
type Explorer struct {
	TraktClientID string
	SimklClientID string
	AniListURL    string
	MALClientID   string
	MALURL        string
}

// ErrNoExplore is a list or service this app doesn't have.
var ErrNoExplore = errors.New("no such list")

const explorePage = 40

var (
	both      = []string{"movie", "show"}
	showsOnly = []string{"show"}
)

// Lists are the lists each service offers here.
func ExploreLists(source string) []ExploreList {
	switch source {
	case "trakt":
		return []ExploreList{{"trending", "Trending", both}, {"popular", "Popular", both}, {"anticipated", "Most anticipated", both},
			{"watched", "Most watched this week", both}}
	case "simkl":
		return []ExploreList{{"trending", "Trending today", both}, {"trending-week", "Trending this week", both}, {"anime", "Anime trending this week", showsOnly}}
	case "anilist":
		return []ExploreList{{"trending", "Trending", both}, {"popular", "Popular", both}, {"top", "Top rated", both}, {"airing", "Airing now", showsOnly}}
	case "myanimelist":
		return []ExploreList{{"airing", "Top airing", showsOnly}, {"popular", "Most popular", showsOnly}, {"top", "Top rated", showsOnly},
			{"upcoming", "Top upcoming", showsOnly}, {"movies", "Top films", []string{"movie"}}}
	}
	return nil
}

func hasList(source, list, kind string) bool {
	for _, l := range ExploreLists(source) {
		if l.ID == list {
			for _, k := range l.Kinds {
				if k == kind {
					return true
				}
			}
		}
	}
	return false
}

// List reads one page (from 1) of a service's list.
func (x *Explorer) List(ctx context.Context, source, list, kind string, page int) ([]ExploreItem, error) {
	if !hasList(source, list, kind) {
		return nil, ErrNoExplore
	}
	if page < 1 {
		page = 1
	}
	switch source {
	case "trakt":
		return x.traktList(ctx, list, kind, page)
	case "simkl":
		return x.simklList(ctx, list, kind, page)
	case "anilist":
		return x.aniList(ctx, list, kind, page, "")
	case "myanimelist":
		return x.malList(ctx, list, page)
	}
	return nil, ErrNoExplore
}

// Search looks a title up on one service.
func (x *Explorer) Search(ctx context.Context, source, kind, query string) ([]ExploreItem, error) {
	query = strings.TrimSpace(query)
	if query == "" || (kind != "movie" && kind != "show") {
		return nil, ErrNoExplore
	}
	switch source {
	case "trakt":
		return x.traktGet(ctx, "/search/"+kind, url.Values{"query": {query}}, kind, 1)
	case "simkl":
		return x.simklSearch(ctx, kind, query)
	case "anilist":
		return x.aniList(ctx, "", kind, 1, query)
	case "myanimelist":
		return x.malSearch(ctx, kind, query)
	}
	return nil, ErrNoExplore
}

// ---------- Trakt ----------

type traktTitle struct {
	Title    string  `json:"title"`
	Year     int     `json:"year"`
	Overview string  `json:"overview"`
	Rating   float64 `json:"rating"`
	Votes    int     `json:"votes"`
	IDs      struct {
		Trakt int    `json:"trakt"`
		Slug  string `json:"slug"`
		IMDB  string `json:"imdb"`
		TMDB  int    `json:"tmdb"`
		TVDB  int    `json:"tvdb"`
	} `json:"ids"`
	Images struct {
		Poster []string `json:"poster"`
	} `json:"images"`
}

func (t traktTitle) item(kind string) ExploreItem {
	it := ExploreItem{Source: "trakt", Kind: kind, Title: t.Title, Year: t.Year, IMDB: t.IDs.IMDB, TMDB: t.IDs.TMDB, TVDB: t.IDs.TVDB,
		Trakt: t.IDs.Trakt, Overview: t.Overview, Score: round1(t.Rating), Votes: t.Votes}
	if len(t.Images.Poster) > 0 && t.Images.Poster[0] != "" {
		it.Poster = httpsURL(t.Images.Poster[0])
	}
	if t.IDs.Slug != "" {
		it.Link = "https://trakt.tv/" + kind + "s/" + t.IDs.Slug
	}
	return it
}

// httpsURL completes an address a service gives without its scheme.
func httpsURL(u string) string {
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	return "https://" + strings.TrimLeft(u, "/")
}

func round1(f float64) float64 { return float64(int(f*10+.5)) / 10 }

func (x *Explorer) traktList(ctx context.Context, list, kind string, page int) ([]ExploreItem, error) {
	path := "/" + kind + "s/" + list
	if list == "watched" {
		path += "/weekly"
	}
	return x.traktGet(ctx, path, nil, kind, page)
}

// traktGet reads a Trakt list. Trending, anticipated, watched and search
// wrap each title ({"watchers": 3, "movie": {...}}); popular gives it bare.
func (x *Explorer) traktGet(ctx context.Context, path string, q url.Values, kind string, page int) ([]ExploreItem, error) {
	if x.TraktClientID == "" {
		return nil, errors.New("Trakt isn't set up")
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("extended", "full,images")
	q.Set("limit", strconv.Itoa(explorePage))
	q.Set("page", strconv.Itoa(page))
	res, err := do(ctx, "GET", traktAPI+path+"?"+q.Encode(), map[string]string{"trakt-api-version": "2", "trakt-api-key": x.TraktClientID}, nil)
	if err != nil {
		return nil, err
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(res.Body, &rows); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	out := []ExploreItem{}
	for _, row := range rows {
		var t traktTitle
		raw, wrapped := row[kind]
		if !wrapped {
			raw, _ = json.Marshal(row)
		}
		if json.Unmarshal(raw, &t) != nil || t.Title == "" {
			continue
		}
		it := t.item(kind)
		if wrapped {
			it.Note = traktNote(row)
		}
		out = append(out, it)
	}
	return out, nil
}

func traktNote(row map[string]json.RawMessage) string {
	for _, f := range []struct{ key, words string }{{"watchers", "watching now"}, {"list_count", "lists"}, {"watcher_count", "people this week"}} {
		var n int
		if json.Unmarshal(row[f.key], &n) == nil && n > 0 {
			return commas(n) + " " + f.words
		}
	}
	return ""
}

func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// TraktRating is Trakt's own score for a title, by its IMDb id or Trakt id.
func (x *Explorer) TraktRating(ctx context.Context, kind, id string) (float64, int, error) {
	if x.TraktClientID == "" || id == "" {
		return 0, 0, ErrNoExplore
	}
	var r struct {
		Rating float64 `json:"rating"`
		Votes  int     `json:"votes"`
	}
	err := doJSON(ctx, "GET", traktAPI+"/"+kind+"s/"+url.PathEscape(id)+"/ratings",
		map[string]string{"trakt-api-version": "2", "trakt-api-key": x.TraktClientID}, nil, &r)
	return round1(r.Rating), r.Votes, err
}

// ---------- Simkl ----------

// Simkl's trending lists are ready-made files on their own address
// (api.simkl.org/api-reference/trending), 100 titles each, redone hourly or
// daily. A var so tests can use a local server.
var simklData = "https://data.simkl.in"

// flexInt reads a number Simkl gives as either 123 or "123".
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	n, _ := strconv.Atoi(strings.Trim(string(b), `"`))
	*f = flexInt(n)
	return nil
}

type simklTitle struct {
	Title    string  `json:"title"`
	Year     flexInt `json:"year"`
	Released string  `json:"release_date"`
	Poster   string  `json:"poster"`
	Overview string  `json:"overview"`
	URL      string  `json:"url"` // the path on simkl.com, in the trending files
	Anime    string  `json:"anime_type"`
	Watched  flexInt `json:"watched"`
	IDs      struct {
		Simkl   flexInt `json:"simkl_id"`
		SimklID flexInt `json:"simkl"`
		Slug    string  `json:"slug"`
		IMDB    string  `json:"imdb"`
		TMDB    flexInt `json:"tmdb"`
		TVDB    flexInt `json:"tvdb"`
		MAL     flexInt `json:"mal"`
		AniList flexInt `json:"anilist"`
	} `json:"ids"`
	Ratings struct {
		Simkl struct {
			Rating float64 `json:"rating"`
			Votes  int     `json:"votes"`
		} `json:"simkl"`
	} `json:"ratings"`
}

func (t simklTitle) item(kind, section string) ExploreItem {
	id := int(t.IDs.Simkl)
	if id == 0 {
		id = int(t.IDs.SimklID)
	}
	it := ExploreItem{Source: "simkl", Kind: kind, Title: t.Title, Year: int(t.Year), IMDB: t.IDs.IMDB, TMDB: int(t.IDs.TMDB), TVDB: int(t.IDs.TVDB),
		Simkl: id, MAL: int(t.IDs.MAL), AniList: int(t.IDs.AniList), Overview: t.Overview, Score: round1(t.Ratings.Simkl.Rating), Votes: t.Ratings.Simkl.Votes}
	if it.Year == 0 && len(t.Released) >= 4 {
		// "release_date" comes as 2024-05-01 or 5/1/2024.
		for _, part := range strings.FieldsFunc(t.Released, func(r rune) bool { return r == '-' || r == '/' }) {
			if y, _ := strconv.Atoi(part); y > 1800 {
				it.Year = y
			}
		}
	}
	if t.Poster != "" {
		it.Poster = "https://simkl.in/posters/" + t.Poster + "_m.jpg"
	}
	if strings.HasPrefix(t.URL, "/") && !strings.HasPrefix(t.URL, "//") {
		it.Link = "https://simkl.com" + t.URL
	} else if id > 0 {
		it.Link = "https://simkl.com/" + section + "/" + strconv.Itoa(id)
	}
	if t.Watched > 0 {
		it.Note = commas(int(t.Watched)) + " watched"
	}
	return it
}

func (x *Explorer) simklGet(ctx context.Context, address string, q url.Values, kind, section string) ([]ExploreItem, error) {
	if x.SimklClientID == "" {
		return nil, errors.New("Simkl isn't set up")
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("client_id", x.SimklClientID)
	q.Set("app-name", "backtrackarr")
	q.Set("app-version", model.Version)
	var rows []simklTitle
	// The address holds the client id, so an error never quotes it.
	if err := withoutURL(doJSON(ctx, "GET", address+"?"+q.Encode(), nil, nil, &rows)); err != nil {
		return nil, err
	}
	out := []ExploreItem{}
	for _, t := range rows {
		if t.Title != "" && !(kind == "show" && t.Anime == "movie") {
			out = append(out, t.item(kind, section))
		}
	}
	return out, nil
}

func (x *Explorer) simklList(ctx context.Context, list, kind string, page int) ([]ExploreItem, error) {
	section, when := "movies", "today"
	if kind == "show" {
		section = "tv"
	}
	switch list {
	case "trending-week":
		when = "week"
	case "anime":
		section, when = "anime", "week"
	}
	all, err := x.simklGet(ctx, simklData+"/discover/trending/"+section+"/"+when+"_100.json", nil, kind, section)
	if err != nil {
		return nil, err
	}
	from := min((page-1)*explorePage, len(all))
	return all[from:min(from+explorePage, len(all))], nil
}

func (x *Explorer) simklSearch(ctx context.Context, kind, query string) ([]ExploreItem, error) {
	typ, section := "movie", "movies"
	if kind == "show" {
		typ, section = "tv", "tv"
	}
	return x.simklGet(ctx, simklAPI+"/search/"+typ, url.Values{"q": {query}, "extended": {"full"}, "limit": {"20"}}, kind, section)
}

// ---------- AniList ----------

const aniExploreQuery = `query ($page: Int, $sort: [MediaSort], $status: MediaStatus, $formats: [MediaFormat], $search: String) {
  Page(page: $page, perPage: 40) {
    media(type: ANIME, sort: $sort, status: $status, format_in: $formats, search: $search, isAdult: false) {
      id idMal format episodes averageScore popularity siteUrl
      title { romaji english }
      startDate { year }
      coverImage { large }
      description(asHtml: false)
    }
  }
}`

func (x *Explorer) aniList(ctx context.Context, list, kind string, page int, search string) ([]ExploreItem, error) {
	vars := M{"page": page}
	if kind == "movie" {
		vars["formats"] = []string{"MOVIE"}
	} else {
		vars["formats"] = []string{"TV", "TV_SHORT", "ONA", "OVA", "SPECIAL"}
	}
	switch list {
	case "trending":
		vars["sort"] = []string{"TRENDING_DESC"}
	case "popular":
		vars["sort"] = []string{"POPULARITY_DESC"}
	case "top":
		vars["sort"] = []string{"SCORE_DESC"}
	case "airing":
		vars["sort"], vars["status"] = []string{"TRENDING_DESC"}, "RELEASING"
	default:
		vars["sort"], vars["search"] = []string{"SEARCH_MATCH"}, search
	}
	var res struct {
		Page struct {
			Media []struct {
				ID         int    `json:"id"`
				IDMal      int    `json:"idMal"`
				Episodes   int    `json:"episodes"`
				Score      int    `json:"averageScore"`
				Popularity int    `json:"popularity"`
				SiteURL    string `json:"siteUrl"`
				Title      struct {
					Romaji  string `json:"romaji"`
					English string `json:"english"`
				} `json:"title"`
				StartDate struct {
					Year int `json:"year"`
				} `json:"startDate"`
				Cover struct {
					Large string `json:"large"`
				} `json:"coverImage"`
				Description string `json:"description"`
			} `json:"media"`
		} `json:"Page"`
	}
	if err := gql(ctx, aniListAPIOr(x.AniListURL), "", aniExploreQuery, vars, &res); err != nil {
		return nil, err
	}
	out := []ExploreItem{}
	for _, m := range res.Page.Media {
		title := m.Title.English
		if title == "" {
			title = m.Title.Romaji
		}
		if title == "" {
			continue
		}
		it := ExploreItem{Source: "anilist", Kind: kind, Title: title, Year: m.StartDate.Year, AniList: m.ID, MAL: m.IDMal, Poster: m.Cover.Large,
			Overview: plainText(m.Description), Score: float64(m.Score) / 10, Link: m.SiteURL}
		if m.Popularity > 0 {
			it.Note = commas(m.Popularity) + " have it on a list"
		}
		out = append(out, it)
	}
	return out, nil
}

// plainText takes the few tags AniList leaves in a description out of it.
func plainText(s string) string {
	s = strings.NewReplacer("<br>", "\n", "<br />", "\n", "<br/>", "\n", "<i>", "", "</i>", "", "<b>", "", "</b>", "").Replace(s)
	for {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			break
		}
		j := strings.IndexByte(s[i:], '>')
		if j < 0 {
			break
		}
		s = s[:i] + s[i+j+1:]
	}
	return strings.TrimSpace(s)
}

// ---------- MyAnimeList ----------

type malPage struct {
	Data []struct {
		Node struct {
			ID      int    `json:"id"`
			Title   string `json:"title"`
			Picture struct {
				Medium string `json:"medium"`
				Large  string `json:"large"`
			} `json:"main_picture"`
			Mean      float64 `json:"mean"`
			Voters    int     `json:"num_scoring_users"`
			Start     string  `json:"start_date"`
			MediaType string  `json:"media_type"`
			Synopsis  string  `json:"synopsis"`
			Members   int     `json:"num_list_users"`
			AltTitles struct {
				En string `json:"en"`
			} `json:"alternative_titles"`
		} `json:"node"`
	} `json:"data"`
}

const malFields = "mean,num_scoring_users,start_date,media_type,synopsis,num_list_users,alternative_titles"

func (x *Explorer) malGet(ctx context.Context, path string, q url.Values, want string) ([]ExploreItem, error) {
	if x.MALClientID == "" {
		return nil, errors.New("MyAnimeList isn't set up")
	}
	base := x.MALURL
	if base == "" {
		base = "https://api.myanimelist.net"
	}
	q.Set("fields", malFields)
	q.Set("nsfw", "false")
	var p malPage
	if err := doJSON(ctx, "GET", base+"/v2"+path+"?"+q.Encode(), map[string]string{"X-MAL-CLIENT-ID": x.MALClientID}, nil, &p); err != nil {
		return nil, err
	}
	out := []ExploreItem{}
	for _, d := range p.Data {
		n := d.Node
		kind := "show"
		if n.MediaType == "movie" {
			kind = "movie"
		}
		if n.Title == "" || (want != "" && kind != want) {
			continue
		}
		it := ExploreItem{Source: "myanimelist", Kind: kind, Title: n.Title, MAL: n.ID, Poster: n.Picture.Large, Overview: n.Synopsis,
			Score: round1(n.Mean), Votes: n.Voters, Link: "https://myanimelist.net/anime/" + strconv.Itoa(n.ID)}
		if n.AltTitles.En != "" {
			it.Title = n.AltTitles.En
		}
		if it.Poster == "" {
			it.Poster = n.Picture.Medium
		}
		if len(n.Start) >= 4 {
			it.Year, _ = strconv.Atoi(n.Start[:4])
		}
		if n.Members > 0 {
			it.Note = commas(n.Members) + " have it on a list"
		}
		out = append(out, it)
	}
	return out, nil
}

func (x *Explorer) malList(ctx context.Context, list string, page int) ([]ExploreItem, error) {
	typ := map[string]string{"airing": "airing", "popular": "bypopularity", "top": "tv", "upcoming": "upcoming", "movies": "movie"}[list]
	return x.malGet(ctx, "/anime/ranking", url.Values{"ranking_type": {typ}, "limit": {strconv.Itoa(explorePage)},
		"offset": {strconv.Itoa((page - 1) * explorePage)}}, "")
}

func (x *Explorer) malSearch(ctx context.Context, kind, query string) ([]ExploreItem, error) {
	if len([]rune(query)) < 3 {
		return []ExploreItem{}, nil // MyAnimeList refuses shorter searches
	}
	return x.malGet(ctx, "/anime", url.Values{"q": {query}, "limit": {"30"}}, kind)
}
