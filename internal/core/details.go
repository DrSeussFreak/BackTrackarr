package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Posters and details for title pages: your Plex library first, since it is
// already connected and matches what you own, then TMDB. Nothing is fetched
// until a title's page is opened. Details are then kept for a month and
// pictures are kept on disk in <data>/art, which can be deleted at any time.

// TitleInfo is what a title page shows about a movie, show or episode.
type TitleInfo struct {
	Summary  string   `json:"summary,omitempty"`
	Tagline  string   `json:"tagline,omitempty"`
	Genres   []string `json:"genres,omitempty"`
	Cast     []string `json:"cast,omitempty"`
	Minutes  int      `json:"minutes,omitempty"`
	Pages    int      `json:"pages,omitempty"`
	Released string   `json:"released,omitempty"`
	Rated    string   `json:"rated,omitempty"` // PG-13, TV-MA...
	Studio   string   `json:"studio,omitempty"`
	Poster   string   `json:"poster,omitempty"` // an address on this site
	From     string   `json:"from,omitempty"`   // Plex | TMDB | Comic Vine | Google Books

	// More about a movie or show, mostly from TMDB.
	People   []CastMember `json:"people,omitempty"` // cast with their roles
	Crew     []string     `json:"crew,omitempty"`   // "Directed by …", "Created by …"
	Network  string       `json:"network,omitempty"`
	Status   string       `json:"status,omitempty"` // Returning Series, Ended...
	Seasons  int          `json:"seasons,omitempty"`
	Episodes int          `json:"episodes,omitempty"`
	NextAir  string       `json:"next_air,omitempty"` // YYYY-MM-DD
	NextName string       `json:"next_name,omitempty"`
	Score    float64      `json:"score,omitempty"` // TMDB users, out of 10
	Votes    int          `json:"votes,omitempty"`
	Trailer  string       `json:"trailer,omitempty"`
	Homepage string       `json:"homepage,omitempty"`
	IDs      model.IDs    `json:"ids,omitempty"`

	// Built for each page, never cached.
	Links   []Link         `json:"-"`
	Library []LibraryEntry `json:"-"`
	Plex    PlexRef        `json:"-"` // the item on the Plex server, when it is there
	// AutoDelete is the title's auto-delete choice, on a show's or movie's own page.
	AutoDelete *TitleDelete `json:"-"`
}

// PlexRef names one item on a Plex server: the server's machine identifier
// and the item's rating key.
type PlexRef struct {
	Server string
	Key    string
}

func refOf(p *store.PlexEntry) PlexRef {
	if p == nil {
		return PlexRef{}
	}
	return PlexRef{Server: p.ServerID, Key: p.RatingKey}
}

func (t TitleInfo) Empty() bool {
	return t.Summary == "" && t.Poster == "" && len(t.Genres) == 0 && len(t.Cast) == 0 && len(t.Links) == 0 && len(t.Library) == 0
}

type plexTags []struct {
	Tag string `json:"tag"`
}

func (t plexTags) names(limit int) []string {
	var out []string
	for _, x := range t {
		if x.Tag != "" && len(out) < limit {
			out = append(out, x.Tag)
		}
	}
	return out
}

func plexInfo(raw []byte, ratingKey string) TitleInfo {
	var d struct {
		Summary  string   `json:"summary"`
		Tagline  string   `json:"tagline"`
		Duration int64    `json:"duration"`
		Released string   `json:"originallyAvailableAt"`
		Rated    string   `json:"contentRating"`
		Studio   string   `json:"studio"`
		Thumb    string   `json:"thumb"`
		Genre    plexTags `json:"Genre"`
		Role     plexTags `json:"Role"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return TitleInfo{}
	}
	info := TitleInfo{Summary: strings.TrimSpace(d.Summary), Tagline: d.Tagline, Genres: d.Genre.names(6), Cast: d.Role.names(10),
		Minutes: int(d.Duration / 60000), Released: d.Released, Rated: d.Rated, Studio: d.Studio, From: "Plex"}
	if d.Thumb != "" && ratingKey != "" {
		info.Poster = "/art/plex/" + url.PathEscape(ratingKey)
	}
	return info
}

type tmdbInfo struct {
	Overview string `json:"overview"`
	Tagline  string `json:"tagline"`
	Runtime  int    `json:"runtime"`
	Released string `json:"release_date"`
	FirstAir string `json:"first_air_date"`
	Poster   string `json:"poster_path"`
	RunTimes []int  `json:"episode_run_time"`
	Genres   []struct {
		Name string `json:"name"`
	} `json:"genres"`
	Credits struct {
		Cast []struct {
			Name      string `json:"name"`
			Character string `json:"character"`
			Photo     string `json:"profile_path"`
		} `json:"cast"`
		Crew []struct {
			Name string `json:"name"`
			Job  string `json:"job"`
		} `json:"crew"`
	} `json:"credits"`
	CreatedBy []struct {
		Name string `json:"name"`
	} `json:"created_by"`
	Networks []struct {
		Name string `json:"name"`
	} `json:"networks"`
	Status   string  `json:"status"`
	Seasons  int     `json:"number_of_seasons"`
	Episodes int     `json:"number_of_episodes"`
	Score    float64 `json:"vote_average"`
	Votes    int     `json:"vote_count"`
	Homepage string  `json:"homepage"`
	IMDB     string  `json:"imdb_id"`
	NextEp   *struct {
		Name    string `json:"name"`
		AirDate string `json:"air_date"`
	} `json:"next_episode_to_air"`
	External struct {
		IMDB string `json:"imdb_id"`
		TVDB int    `json:"tvdb_id"`
	} `json:"external_ids"`
	Videos struct {
		Results []struct {
			Site     string `json:"site"`
			Key      string `json:"key"`
			Type     string `json:"type"`
			Official bool   `json:"official"`
		} `json:"results"`
	} `json:"videos"`
}

var tmdbPosterName = regexp.MustCompile(`^[A-Za-z0-9]+\.(jpg|png)$`)

func titleInfoKey(typ string, id int) string {
	return fmt.Sprintf("info2|%s|%d|%s", typ, id, time.Now().Format("2006-01"))
}

// cachedTitleInfo is tmdbTitleInfo's saved answer, if there is one, without
// asking TMDB.
func (e *Engine) cachedTitleInfo(ctx context.Context, typ string, id int) (TitleInfo, bool) {
	var info TitleInfo
	if v, _ := e.st.GetKV(ctx, titleInfoKey(typ, id)); v != "" && json.Unmarshal([]byte(v), &info) == nil {
		return info, true
	}
	return info, false
}

// tmdbTitleInfo reads a movie's or show's details from TMDB. Kept for a month.
func (e *Engine) tmdbTitleInfo(ctx context.Context, typ string, id int) TitleInfo {
	if e.cfg.TMDBKey == "" || id == 0 {
		return TitleInfo{}
	}
	if info, ok := e.cachedTitleInfo(ctx, typ, id); ok {
		return info
	}
	key := titleInfoKey(typ, id)
	var d tmdbInfo
	if err := e.tmdb(ctx, fmt.Sprintf("/%s/%d", typ, id), url.Values{"append_to_response": {"credits,external_ids,videos"}}, &d); err != nil {
		return TitleInfo{}
	}
	info := TitleInfo{Summary: strings.TrimSpace(d.Overview), Tagline: d.Tagline, Minutes: d.Runtime, Released: d.Released, From: "TMDB"}
	if typ == "tv" {
		info.Released = d.FirstAir
		if len(d.RunTimes) > 0 {
			info.Minutes = d.RunTimes[0]
		}
	}
	for _, g := range d.Genres {
		info.Genres = append(info.Genres, g.Name)
	}
	for _, c := range d.Credits.Cast {
		if len(info.Cast) < 10 {
			info.Cast = append(info.Cast, c.Name)
		}
		if len(info.People) < 12 {
			p := CastMember{Name: c.Name, Role: strings.TrimSpace(c.Character)}
			if name := strings.TrimPrefix(c.Photo, "/"); tmdbPosterName.MatchString(name) {
				p.Photo = "/art/tmdb/" + name
			}
			info.People = append(info.People, p)
		}
	}
	tmdbExtras(&info, typ, id, d)
	if name := strings.TrimPrefix(d.Poster, "/"); tmdbPosterName.MatchString(name) {
		info.Poster = "/art/tmdb/" + name
	}
	if b, err := json.Marshal(info); err == nil {
		_ = e.st.SetKV(ctx, key, string(b))
	}
	return info
}

// fill takes anything Plex didn't have from a second source.
func (t TitleInfo) fill(other TitleInfo) TitleInfo {
	if t.Empty() {
		return other
	}
	if t.Summary == "" {
		t.Summary = other.Summary
	}
	if t.Poster == "" {
		t.Poster = other.Poster
	}
	if len(t.Genres) == 0 {
		t.Genres = other.Genres
	}
	if len(t.Cast) == 0 {
		t.Cast = other.Cast
	}
	if t.Released == "" {
		t.Released = other.Released
	}
	if t.Minutes == 0 {
		t.Minutes = other.Minutes
	}
	return t
}

// pageTMDB finds a title on TMDB and reads its details, within the
// page's time budget. typ is TMDB's "movie" or "tv"; kind is lookup's
// "movie" or "show". Over budget, ids come back as given and t is empty; the
// answer is cached for the next load.
func (e *Engine) pageTMDB(ctx context.Context, typ, kind, title string, year int, ids model.IDs) (model.IDs, TitleInfo) {
	if e.cfg.TMDBKey == "" {
		return ids, TitleInfo{}
	}
	type answer struct {
		ids model.IDs
		t   TitleInfo
		ok  bool
	}
	a := budgeted(ctx, pageBudget, func(ctx context.Context) answer {
		got := ids
		if got.TMDB == 0 {
			got.TMDB = e.tmdbFind(ctx, typ, got)
		}
		if got.TMDB == 0 {
			if h, err := e.lookup(ctx, kind, title, year); err == nil && h != nil {
				got.Merge(h.IDs)
			}
		}
		return answer{got, e.tmdbTitleInfo(ctx, typ, got.TMDB), true}
	})
	if !a.ok {
		return ids, TitleInfo{}
	}
	return a.ids, a.t
}

// MovieInfo describes a movie.
func (e *Engine) MovieInfo(ctx context.Context, m model.Media) TitleInfo {
	var info TitleInfo
	var plexHit *store.PlexEntry
	ids := m.IDs
	hits, _ := e.st.PlexMovies(ctx, m.Title, m.Year)
	if len(hits) == 0 && e.lookInPlex(ctx, "movie", m.Title) {
		hits, _ = e.st.PlexMovies(ctx, m.Title, m.Year)
	}
	if len(hits) > 0 {
		plexHit = &hits[0]
		info = plexInfo(plexHit.Raw, plexHit.RatingKey)
		ids.Merge(plexIDs(plexHit.Raw))
	}
	recs := e.arrFind(ctx, "movie", m.Title, m.Year, &ids)
	var t TitleInfo
	ids, t = e.pageTMDB(ctx, "movie", "movie", m.Title, m.Year, ids)
	info = info.fill(t)
	info.IDs = ids // what Plex and Sonarr/Radarr say wins over TMDB
	info = info.addExtras(t)
	info.Links = webLinks("movie", info.IDs, info.Homepage)
	info.Library = e.library(ctx, plexHit, "movie", recs)
	info.Plex = refOf(plexHit)
	return info
}

// ShowInfo describes a show. tmdbID may be 0.
func (e *Engine) ShowInfo(ctx context.Context, show string, tmdbID int) TitleInfo {
	var info TitleInfo
	var plexHit *store.PlexEntry
	ids := model.IDs{TMDB: tmdbID}
	hits, _ := e.st.PlexShows(ctx, show)
	if len(hits) == 0 && e.lookInPlex(ctx, "show", show) {
		hits, _ = e.st.PlexShows(ctx, show)
	}
	if len(hits) > 0 {
		plexHit = &hits[0]
		info = plexInfo(plexHit.Raw, plexHit.RatingKey)
		ids.Merge(plexIDs(plexHit.Raw))
	}
	recs := e.arrFind(ctx, "series", show, 0, &ids)
	var t TitleInfo
	ids, t = e.pageTMDB(ctx, "tv", "show", show, 0, ids)
	info = info.fill(t)
	info.IDs = ids // what Plex and Sonarr/Radarr say wins over TMDB
	info = info.addExtras(t)
	info.Links = webLinks("tv", info.IDs, info.Homepage)
	info.Library = e.library(ctx, plexHit, "series", recs)
	info.Plex = refOf(plexHit)
	return info
}

// EpisodeInfo describes one episode: its own summary and still from Plex,
// with the show's poster when the episode has no picture, and links to the
// episode and the show.
func (e *Engine) EpisodeInfo(ctx context.Context, m model.Media) TitleInfo {
	var info TitleInfo
	var plexHit *store.PlexEntry
	eps, _ := e.st.PlexEpisodes(ctx, m.ShowTitle)
	if !slices.ContainsFunc(eps, func(p store.PlexEntry) bool { return p.Season == m.Season && p.Episode == m.Episode }) && e.lookInPlex(ctx, "show", m.ShowTitle) {
		eps, _ = e.st.PlexEpisodes(ctx, m.ShowTitle)
	}
	for i, p := range eps {
		if p.Season == m.Season && p.Episode == m.Episode {
			if m.Season == 0 && (plexIDs(p.Raw).Differs(m.IDs) || m.IDs.Empty() && m.PlexGUID == "" && e.st.PlayedBeforeAiring(ctx, m.ID, p.Released)) {
				continue // an older special that had this number
			}
			plexHit = &eps[i]
			info = plexInfo(e.st.PlexRecord(ctx, p.ServerID, p.RatingKey), p.RatingKey)
			break
		}
	}
	show := e.ShowInfo(ctx, m.ShowTitle, m.ShowIDs.TMDB)
	if info.Poster == "" {
		info.Poster = show.Poster
	}
	if info.Empty() || info.From == "" {
		info.From = show.From
	}
	if len(info.Genres) == 0 {
		info.Genres = show.Genres
	}
	info.Network = show.Network
	epIDs := m.IDs
	if plexHit != nil {
		epIDs.Merge(plexIDs(plexHit.Raw))
	}
	if epIDs.IMDB != "" && epIDs.IMDB != show.IDs.IMDB {
		info.Links = append(info.Links, Link{"Episode on IMDb", "https://www.imdb.com/title/" + url.PathEscape(epIDs.IMDB) + "/"})
	}
	if show.IDs.TMDB != 0 {
		info.Links = append(info.Links, Link{"Episode on TMDB", fmt.Sprintf("https://www.themoviedb.org/tv/%d/season/%d/episode/%d", show.IDs.TMDB, m.Season, m.Episode)})
	}
	for _, l := range show.Links {
		if l.Name != "Official site" {
			l.Name = "Show on " + l.Name
		}
		info.Links = append(info.Links, l)
	}
	if plexHit != nil {
		info.Library = append(info.Library, LibraryEntry{Where: "Plex", Note: "This episode", URL: e.plexLink(ctx, plexHit.RatingKey)})
	}
	info.Plex = refOf(plexHit)
	for _, l := range show.Library {
		if l.Where != "Plex" {
			info.Library = append(info.Library, l)
		}
	}
	return info
}

// ---------- pictures ----------

var artHTTP = &http.Client{Timeout: 20 * time.Second}

var (
	plexKeyName  = regexp.MustCompile(`^[0-9]+$`)
	coverKeyName = regexp.MustCompile(`^[0-9a-f]{20}$`)
)

// Art returns a poster from the disk cache, fetching it the first time.
// source is "plex" (name is a library key) or "tmdb" (name is a file name).
func (e *Engine) Art(ctx context.Context, source, name string) ([]byte, string, error) {
	switch {
	case source == "plex" && plexKeyName.MatchString(name):
	case source == "tmdb" && tmdbPosterName.MatchString(name):
	case source == "cover" && coverKeyName.MatchString(name):
	default:
		return nil, "", errors.New("no such picture")
	}
	dir := filepath.Join(e.cfg.DataDir, "art")
	path := filepath.Join(dir, source+"-"+name)
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		return b, http.DetectContentType(b), nil
	}
	var b []byte
	var err error
	switch source {
	case "plex":
		if e.plex == nil {
			return nil, "", errors.New("Plex isn't connected")
		}
		b, _, err = e.plex.Thumb(ctx, name, 342, 513)
	case "cover":
		b, err = e.fetchCover(ctx, name)
	default:
		b, err = e.fetchTMDBImage(ctx, name)
	}
	if err != nil {
		return nil, "", err
	}
	typ := http.DetectContentType(b)
	if !strings.HasPrefix(typ, "image/") {
		return nil, "", errors.New("that isn't a picture")
	}
	if os.MkdirAll(dir, 0o755) == nil {
		tmp := path + ".part"
		if os.WriteFile(tmp, b, 0o644) == nil {
			_ = os.Rename(tmp, path)
		}
	}
	return b, typ, nil
}

func (e *Engine) fetchTMDBImage(ctx context.Context, name string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.cfg.TMDBImageURL+"/t/p/w342/"+name, nil)
	if err != nil {
		return nil, err
	}
	resp, err := artHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tmdb image: %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// SeasonPlex names a season of a show on the Plex server, found through its
// archived episodes.
func (e *Engine) SeasonPlex(ctx context.Context, show string, season int) PlexRef {
	eps, _ := e.st.PlexEpisodes(ctx, show)
	for _, p := range eps {
		if p.Season == season && p.ParentKey != "" {
			return PlexRef{Server: p.ServerID, Key: p.ParentKey}
		}
	}
	return PlexRef{}
}
