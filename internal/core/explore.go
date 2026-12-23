package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
)

// Explore, for Frontarr: what is trending and popular on Trakt, Simkl,
// AniList, MyAnimeList and TMDB, the owner's Plex watchlist and Plex's
// online search, every public score for one title, and a request in Seerr.
// It only reads the services, with the keys already saved here.

// ExploreSource is one service and whether it can be used now.
type ExploreSource struct {
	ID     string              `json:"id"`
	Label  string              `json:"label"`
	Ready  bool                `json:"ready"`
	Why    string              `json:"why,omitempty"` // what is missing, when not ready
	Search bool                `json:"search"`
	Lists  []sinks.ExploreList `json:"lists"`
}

var movieAndShow = []string{"movie", "show"}

func tmdbExploreLists() []sinks.ExploreList {
	return []sinks.ExploreList{{ID: "trending", Label: "Trending this week", Kinds: movieAndShow}, {ID: "popular", Label: "Popular", Kinds: movieAndShow},
		{ID: "top", Label: "Top rated", Kinds: movieAndShow}, {ID: "upcoming", Label: "Coming soon", Kinds: []string{"movie"}},
		{ID: "airing", Label: "On the air", Kinds: []string{"show"}}}
}

func (e *Engine) explorer() *sinks.Explorer {
	return &sinks.Explorer{TraktClientID: e.cfg.TraktClientID, SimklClientID: e.cfg.SimklClientID, AniListURL: e.cfg.AniListURL,
		MALClientID: e.cfg.MALClientID, MALURL: e.cfg.MALURL}
}

// ExploreSources lists the services in the order Explore shows them.
func (e *Engine) ExploreSources() []ExploreSource {
	need := func(ok bool, what string) (bool, string) {
		if ok {
			return true, ""
		}
		return false, what
	}
	out := []ExploreSource{
		{ID: "plex", Label: "Plex Discover", Search: true, Lists: []sinks.ExploreList{{ID: "watchlist", Label: "Plex watchlist", Kinds: movieAndShow}}},
		{ID: "trakt", Label: "Trakt", Search: true, Lists: sinks.ExploreLists("trakt")},
		{ID: "simkl", Label: "Simkl", Search: true, Lists: sinks.ExploreLists("simkl")},
		{ID: "anilist", Label: "AniList", Search: true, Lists: sinks.ExploreLists("anilist")},
		{ID: "myanimelist", Label: "MyAnimeList", Search: true, Lists: sinks.ExploreLists("myanimelist")},
		{ID: "tmdb", Label: "TMDB", Search: true, Lists: tmdbExploreLists()},
	}
	for i := range out {
		s := &out[i]
		switch s.ID {
		case "plex":
			s.Ready, s.Why = need(e.plex != nil && e.plex.Token != "", "Plex isn't connected in BackTrackarr.")
		case "trakt":
			s.Ready, s.Why = need(e.cfg.TraktClientID != "", "Add Trakt in BackTrackarr, under Sync.")
		case "simkl":
			s.Ready, s.Why = need(e.cfg.SimklClientID != "", "Add Simkl in BackTrackarr, under Sync.")
		case "anilist":
			s.Ready = true // public, no key
		case "myanimelist":
			s.Ready, s.Why = need(e.cfg.MALClientID != "", "Add MyAnimeList in BackTrackarr, under Sync.")
		case "tmdb":
			s.Ready, s.Why = need(e.cfg.TMDBKey != "", "Add a TMDB key in BackTrackarr's settings.")
		}
	}
	return out
}

// ErrExploreNotReady is a service whose key isn't saved here.
var ErrExploreNotReady = errors.New("that service isn't set up")

// exploreCache keeps each list for a while, so a page of Explore costs the
// services one request, however many people open it.
var exploreCache = struct {
	sync.Mutex
	m map[string]exploreCached
}{m: map[string]exploreCached{}}

type exploreCached struct {
	at    time.Time
	items []sinks.ExploreItem
}

const (
	exploreListFor   = 30 * time.Minute
	exploreSearchFor = 10 * time.Minute
)

func exploreCacheGet(key string, keep time.Duration) ([]sinks.ExploreItem, bool) {
	exploreCache.Lock()
	defer exploreCache.Unlock()
	c, ok := exploreCache.m[key]
	if !ok || time.Since(c.at) > keep {
		return nil, false
	}
	return c.items, true
}

func exploreCachePut(key string, items []sinks.ExploreItem) {
	exploreCache.Lock()
	defer exploreCache.Unlock()
	if len(exploreCache.m) > 400 { // searches pile up: start again
		exploreCache.m = map[string]exploreCached{}
	}
	exploreCache.m[key] = exploreCached{time.Now(), items}
}

// Explore reads one page of a service's list, or searches it when query is
// set. kind is movie or show.
func (e *Engine) Explore(ctx context.Context, source, list, kind, query string, page int) ([]sinks.ExploreItem, error) {
	if kind != "movie" && kind != "show" {
		return nil, sinks.ErrNoExplore
	}
	if page < 1 {
		page = 1
	}
	query = strings.TrimSpace(query)
	var src *ExploreSource
	for _, s := range e.ExploreSources() {
		if s.ID == source {
			src = &s
			break
		}
	}
	if src == nil {
		return nil, sinks.ErrNoExplore
	}
	if !src.Ready {
		return nil, fmt.Errorf("%w: %s", ErrExploreNotReady, src.Why)
	}
	key := strings.Join([]string{source, list, kind, strconv.Itoa(page), strings.ToLower(query)}, "|")
	keep := exploreListFor
	if query != "" {
		keep = exploreSearchFor
	}
	if items, ok := exploreCacheGet(key, keep); ok {
		return items, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var items []sinks.ExploreItem
	var err error
	switch {
	case source == "plex":
		items, err = e.explorePlex(cctx, list, kind, query, page)
	case source == "tmdb":
		items, err = e.exploreTMDB(cctx, list, kind, query, page)
	case query != "":
		items, err = e.explorer().Search(cctx, source, kind, query)
	default:
		items, err = e.explorer().List(cctx, source, list, kind, page)
	}
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []sinks.ExploreItem{}
	}
	exploreCachePut(key, items)
	return items, nil
}

func (e *Engine) explorePlex(ctx context.Context, list, kind, query string, page int) ([]sinks.ExploreItem, error) {
	d := plex.NewDiscover(e.plex.Token)
	d.DiscoverURL, d.MetadataURL, d.Every = plexDiscoverURL, plexMetadataURL, plexDiscoverEvery
	var rows []plex.BrowseItem
	var err error
	switch {
	case query != "":
		if page > 1 {
			return nil, nil
		}
		rows, err = d.Search(ctx, kind, query)
	case list == "watchlist":
		rows, err = d.WatchlistPage(ctx, page, 60)
	default:
		return nil, sinks.ErrNoExplore
	}
	if err != nil {
		return nil, err
	}
	var out []sinks.ExploreItem
	for _, r := range rows {
		k := map[string]string{"movie": "movie", "show": "show"}[r.Type]
		if k != kind || r.Title == "" {
			continue
		}
		it := sinks.ExploreItem{Source: "plex", Kind: k, Title: r.Title, Year: r.Year, Plex: r.Key(), Poster: r.Picture(), Overview: r.Summary,
			Score: r.AudienceRating}
		if it.Score == 0 {
			it.Score = r.Rating
		}
		it.IMDB, it.TMDB, it.TVDB = r.IDs()
		out = append(out, it)
	}
	return out, nil
}

func (e *Engine) exploreTMDB(ctx context.Context, list, kind, query string, page int) ([]sinks.ExploreItem, error) {
	typ := "movie"
	if kind == "show" {
		typ = "tv"
	}
	q := url.Values{"page": {strconv.Itoa(page)}}
	var path string
	switch {
	case query != "":
		path = "/search/" + typ
		q.Set("query", query)
	case list == "trending":
		path = "/trending/" + typ + "/week"
	case list == "popular":
		path = "/" + typ + "/popular"
	case list == "top":
		path = "/" + typ + "/top_rated"
	case list == "upcoming" && kind == "movie":
		path = "/movie/upcoming"
	case list == "airing" && kind == "show":
		path = "/tv/on_the_air"
	default:
		return nil, sinks.ErrNoExplore
	}
	var res struct {
		Results []struct {
			ID       int     `json:"id"`
			Title    string  `json:"title"`
			Name     string  `json:"name"`
			Released string  `json:"release_date"`
			FirstAir string  `json:"first_air_date"`
			Overview string  `json:"overview"`
			Poster   string  `json:"poster_path"`
			Rating   float64 `json:"vote_average"`
			Votes    int     `json:"vote_count"`
			Adult    bool    `json:"adult"`
		} `json:"results"`
	}
	if err := e.tmdb(ctx, path, q, &res); err != nil {
		return nil, err
	}
	var out []sinks.ExploreItem
	for _, r := range res.Results {
		title := r.Title + r.Name
		if title == "" || r.Adult {
			continue
		}
		it := sinks.ExploreItem{Source: "tmdb", Kind: kind, Title: title, Year: yearOf(r.Released + r.FirstAir), TMDB: r.ID, Overview: r.Overview,
			Score: float64(int(r.Rating*10+.5)) / 10, Votes: r.Votes, Link: "https://www.themoviedb.org/" + typ + "/" + strconv.Itoa(r.ID)}
		if r.Poster != "" && e.cfg.TMDBImageURL != "" {
			it.Poster = e.cfg.TMDBImageURL + "/t/p/w342" + r.Poster
		}
		out = append(out, it)
	}
	return out, nil
}

// ---------- scores ----------

// ExploreScore is one service's score for a title, as that service shows it.
type ExploreScore struct {
	Source string `json:"source"`
	Label  string `json:"label"`
	Value  string `json:"value"` // "7.8", "92%"
	Votes  int    `json:"votes,omitempty"`
	Link   string `json:"link,omitempty"`
}

var scoreCache = struct {
	sync.Mutex
	m map[string]scoreCached
}{m: map[string]scoreCached{}}

type scoreCached struct {
	at     time.Time
	scores []ExploreScore
}

var mdbScoreLabels = map[string]string{"imdb": "IMDb", "metacritic": "Metacritic", "metacriticuser": "Metacritic users", "trakt": "Trakt",
	"tomatoes": "Rotten Tomatoes", "popcorn": "Rotten Tomatoes audience", "tomatoesaudience": "Rotten Tomatoes audience", "tmdb": "TMDB",
	"letterboxd": "Letterboxd", "rogerebert": "Roger Ebert", "myanimelist": "MyAnimeList"}

// mdbPercent are the scores MDBList gives out of 100 that are shown so.
var mdbPercent = map[string]bool{"metacritic": true, "tomatoes": true, "popcorn": true, "tomatoesaudience": true, "trakt": true, "tmdb": true}

// ExploreScores gathers every score known for one title: TMDB's, IMDb's and
// Rotten Tomatoes' (with an OMDb key), Trakt's, and with an MDBList key
// Metacritic's, Letterboxd's and the rest. A service that fails is left out.
func (e *Engine) ExploreScores(ctx context.Context, kind, imdb string, tmdb int) []ExploreScore {
	if kind != "movie" && kind != "show" || (imdb == "" && tmdb == 0) {
		return []ExploreScore{}
	}
	key := fmt.Sprintf("%s|%s|%d", kind, imdb, tmdb)
	scoreCache.Lock()
	c, ok := scoreCache.m[key]
	scoreCache.Unlock()
	if ok && time.Since(c.at) < 12*time.Hour {
		return c.scores
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out := []ExploreScore{}
	have := map[string]bool{}
	add := func(s ExploreScore) {
		if s.Value != "" && !have[s.Source] {
			have[s.Source] = true
			out = append(out, s)
		}
	}
	one := func(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) }
	if tmdb > 0 && e.cfg.TMDBKey != "" {
		if d, err := e.tmdbDetails(cctx, kind, tmdb); err == nil && d != nil {
			if imdb == "" {
				imdb = d.IMDB
			}
			if d.Votes > 0 {
				typ := map[string]string{"movie": "movie", "show": "tv"}[kind]
				add(ExploreScore{Source: "tmdb", Label: "TMDB", Value: one(d.Rating), Votes: d.Votes, Link: "https://www.themoviedb.org/" + typ + "/" + strconv.Itoa(tmdb)})
			}
		}
	}
	if o, err := e.omdb(cctx, imdb); err == nil && o != nil {
		if o.Rating > 0 {
			add(ExploreScore{Source: "imdb", Label: "IMDb", Value: one(o.Rating), Votes: o.Votes, Link: "https://www.imdb.com/title/" + imdb + "/"})
		}
		add(ExploreScore{Source: "tomatoes", Label: "Rotten Tomatoes", Value: o.RT})
	}
	if imdb != "" {
		if r, votes, err := e.explorer().TraktRating(cctx, kind, imdb); err == nil && votes > 0 {
			add(ExploreScore{Source: "trakt", Label: "Trakt", Value: strconv.Itoa(int(r*10+.5)) + "%", Votes: votes, Link: "https://trakt.tv/search/imdb/" + imdb})
		}
	}
	for _, s := range e.mdbScores(cctx, kind, imdb, tmdb) {
		add(s)
	}
	scoreCache.Lock()
	if len(scoreCache.m) > 2000 {
		scoreCache.m = map[string]scoreCached{}
	}
	scoreCache.m[key] = scoreCached{time.Now(), out}
	scoreCache.Unlock()
	return out
}

// mdbScores reads MDBList's collected ratings for a title. The key goes in
// the address, so an error never quotes it.
func (e *Engine) mdbScores(ctx context.Context, kind, imdb string, tmdb int) []ExploreScore {
	if e.cfg.MDBListKey == "" || e.cfg.MDBListURL == "" {
		return nil
	}
	provider, id := "imdb", imdb
	if id == "" {
		provider, id = "tmdb", strconv.Itoa(tmdb)
	}
	u := e.cfg.MDBListURL + "/" + provider + "/" + kind + "/" + url.PathEscape(id) + "?" + url.Values{"apikey": {e.cfg.MDBListKey}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	resp, err := tmdbHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var res struct {
		Ratings []struct {
			Source string   `json:"source"`
			Value  *float64 `json:"value"`
			Votes  *int     `json:"votes"`
			URL    any      `json:"url"`
		} `json:"ratings"`
	}
	if json.NewDecoder(resp.Body).Decode(&res) != nil {
		return nil
	}
	var out []ExploreScore
	for _, r := range res.Ratings {
		label := mdbScoreLabels[r.Source]
		if label == "" || r.Value == nil || *r.Value <= 0 {
			continue
		}
		s := ExploreScore{Source: r.Source, Label: label}
		if r.Source == "popcorn" {
			s.Source = "tomatoesaudience"
		}
		if mdbPercent[r.Source] {
			s.Value = strconv.Itoa(int(*r.Value+.5)) + "%"
		} else {
			s.Value = strconv.FormatFloat(*r.Value, 'f', 1, 64)
		}
		if r.Votes != nil {
			s.Votes = *r.Votes
		}
		if link, _ := r.URL.(string); strings.HasPrefix(link, "https://") {
			s.Link = link
		}
		out = append(out, s)
	}
	return out
}

// ---------- Seerr ----------

// SeerrReady says whether a request can be sent to Jellyseerr or Overseerr.
func (e *Engine) SeerrReady() bool { return e.cfg.SeerrURL != "" && e.cfg.SeerrKey != "" }

// RequestTitleInSeerr asks Jellyseerr or Overseerr for a title found in
// Explore. It needs the TMDB id; with only an IMDb id it asks TMDB for it.
// AniList and MyAnimeList give neither, so then Seerr is searched, and only
// a title with the same name from the same year (or one apart) is taken.
func (e *Engine) RequestTitleInSeerr(ctx context.Context, kind, title string, year int, imdb string, tmdb int) (string, error) {
	if !e.SeerrReady() {
		return "", errors.New("Jellyseerr isn't connected")
	}
	if kind != "movie" && kind != "show" {
		return "", errors.New("only films and shows can be requested")
	}
	mediaType := "movie"
	if kind == "show" {
		mediaType = "tv"
	}
	if tmdb == 0 && strings.HasPrefix(imdb, "tt") && e.cfg.TMDBKey != "" {
		var found struct {
			Movies []struct {
				ID int `json:"id"`
			} `json:"movie_results"`
			Shows []struct {
				ID int `json:"id"`
			} `json:"tv_results"`
		}
		if err := e.tmdb(ctx, "/find/"+imdb, url.Values{"external_source": {"imdb_id"}}, &found); err == nil {
			if kind == "movie" && len(found.Movies) > 0 {
				tmdb = found.Movies[0].ID
			} else if kind == "show" && len(found.Shows) > 0 {
				tmdb = found.Shows[0].ID
			}
		}
	}
	if tmdb == 0 {
		var err error
		if tmdb, err = e.seerrFind(ctx, mediaType, title, year); err != nil {
			return "", err
		}
	}
	body := map[string]any{"mediaType": mediaType, "mediaId": tmdb}
	if mediaType == "tv" {
		body["seasons"] = "all"
	}
	code, err := e.seerrDo(ctx, http.MethodPost, "/request", body, nil)
	if err != nil {
		return "", err
	}
	switch {
	case code >= 200 && code < 300:
		return "Requested " + strconv.Quote(title) + " in Jellyseerr", nil
	case code == http.StatusConflict:
		return strconv.Quote(title) + " is already requested in Jellyseerr", nil
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return "", errors.New("Jellyseerr rejected the API key")
	}
	return "", fmt.Errorf("Jellyseerr answered HTTP %d", code)
}

// seerrFind looks a title up in Seerr by its exact name and its year.
func (e *Engine) seerrFind(ctx context.Context, mediaType, title string, year int) (int, error) {
	notFound := fmt.Errorf("Jellyseerr has no exact match for %q", title)
	if year == 0 {
		return 0, notFound
	}
	var res struct {
		Results []struct {
			ID           int    `json:"id"`
			MediaType    string `json:"mediaType"`
			Title        string `json:"title"`
			Name         string `json:"name"`
			OrigTitle    string `json:"originalTitle"`
			OrigName     string `json:"originalName"`
			ReleaseDate  string `json:"releaseDate"`
			FirstAirDate string `json:"firstAirDate"`
		} `json:"results"`
	}
	// Seerr rejects "+" for spaces in its search.
	q := strings.ReplaceAll(url.QueryEscape(title), "+", "%20")
	code, err := e.seerrDo(ctx, http.MethodGet, "/search?page=1&query="+q, nil, &res)
	if err != nil {
		return 0, err
	}
	if code != http.StatusOK {
		return 0, fmt.Errorf("Jellyseerr search answered HTTP %d", code)
	}
	plain := func(s string) string {
		return strings.Map(func(c rune) rune {
			if unicode.IsLetter(c) || unicode.IsDigit(c) {
				return unicode.ToLower(c)
			}
			return -1
		}, s)
	}
	want := plain(title)
	for _, r := range res.Results {
		y := yearOf(r.ReleaseDate + r.FirstAirDate)
		if r.MediaType != mediaType || want == "" || y == 0 || absInt(y-year) > 1 {
			continue
		}
		for _, n := range []string{r.Title, r.Name, r.OrigTitle, r.OrigName} {
			if plain(n) == want {
				return r.ID, nil
			}
		}
	}
	return 0, notFound
}

// ---------- a play finished in Frontarr ----------

// FrontarrSource labels plays Frontarr reported itself.
const FrontarrSource = "frontarr"

// FrontarrPlay is something a person finished watching in Frontarr.
type FrontarrPlay struct {
	User         string // the Plex person, as plays here are named
	Owner        bool
	At           time.Time
	Progress     float64 // percent
	Player       string
	SectionID    string
	SectionTitle string
	Media        model.Media
}

// Results of FrontarrWatched.
const (
	FrontarrRecorded = "recorded" // new here; sent on to the sync services
	FrontarrKnown    = "known"    // already here (from Plex or another source): nothing sent again
	FrontarrEarly    = "early"    // not far enough in to count as watched
)

// frontarrSame is how long after a play a report from Frontarr of the same
// title is taken to be that play: a film paused in the evening and finished
// the next morning. Someone who really watches it again within a day is
// still counted, from Plex's own report.
const frontarrSame = 24 * time.Hour

// OwnerPerson is the server owner's name as plays here are kept under, or ""
// when it can't be told: then nothing is guessed.
func (e *Engine) OwnerPerson(ctx context.Context) string {
	if name := e.plexOwnerName(ctx); name != "" {
		return name
	}
	if users, err := e.VisibleUsers(ctx); err == nil && len(users) == 1 {
		return users[0].Name
	}
	return ""
}

// FrontarrWatched takes a play Frontarr finished. Frontarr's plays normally
// arrive through Plex as well, so this goes through the same door as every
// other source: a play of the same title by the same person within three
// hours counts once, is recorded once and is sent to Trakt and the others
// once, whichever report comes first.
func (e *Engine) FrontarrWatched(ctx context.Context, p FrontarrPlay) (string, error) {
	m := p.Media
	if m.Kind != model.Movie && m.Kind != model.Episode {
		return "", errors.New("only films and episodes are tracked")
	}
	if m.Title == "" || strings.TrimSpace(p.User) == "" {
		return "", errors.New("a play needs a title and a person")
	}
	if m.PlexGUID == "" && needsIDs(m) {
		return "", errors.New("that title has no IMDb, TMDB or TVDB id, so it can't be matched")
	}
	if m.Kind == model.Episode && (m.ShowTitle == "" || m.Episode == 0) {
		return "", errors.New("an episode needs its show and its number")
	}
	if p.Progress < e.watchedAt(m.Kind) {
		return FrontarrEarly, nil
	}
	now := time.Now()
	if p.At.IsZero() || p.At.After(now.Add(5*time.Minute)) || p.At.Before(now.Add(-30*24*time.Hour)) {
		p.At = now
	}
	if err := e.st.UpsertMedia(ctx, &m); err != nil {
		return "", err
	}
	before, err := e.st.MediaPlays(ctx, m.ID, "") // everyone's: a combined name records under another
	if err != nil {
		return "", err
	}
	as := p.User
	if to := e.st.Aliases(ctx)[strings.ToLower(as)]; to != "" {
		as = to // combined with someone on the People page
	}
	mine, err := e.st.MediaPlays(ctx, m.ID, as)
	if err != nil {
		return "", err
	}
	for _, x := range mine {
		if d := p.At.Sub(time.Unix(x.WatchedAt, 0)); d < frontarrSame && d > -frontarrSame {
			return FrontarrKnown, nil
		}
	}
	ev := model.Event{Action: model.ActWatched, Media: m, User: p.User, Owner: p.Owner, Player: p.Player, Product: "Frontarr",
		At: p.At, Source: FrontarrSource, Progress: p.Progress, Private: e.IsPrivateSection(p.SectionTitle, p.SectionID)}
	if err := e.Ingest(ctx, ev, false); err != nil {
		return "", err
	}
	after, err := e.st.MediaPlays(ctx, m.ID, "")
	if err != nil {
		return "", err
	}
	if len(after) > len(before) {
		return FrontarrRecorded, nil
	}
	return FrontarrKnown, nil
}

// SyncSendsFor says whether this person's plays go out to the sync
// services at all (Settings → who is synced).
func (e *Engine) SyncSendsFor(user string, owner bool) bool {
	return e.allowed(model.Event{User: user, Owner: owner})
}
