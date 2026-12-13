package plex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// The owner's online Plex watchlist (plex.tv, not the media server).
//
// Endpoints follow python-plexapi 4.18.3, plexapi/myplex.py (MyPlexAccount):
//
//	DISCOVER = 'https://discover.provider.plex.tv'
//	METADATA = 'https://metadata.provider.plex.tv'
//	watchlist():      GET {DISCOVER}/library/sections/watchlist/all?includeCollections=1&includeExternalMedia=1
//	addToWatchlist(): PUT {DISCOVER}/actions/addToWatchlist?ratingKey=<last part of the plex:// guid>
//	searchDiscover(): GET {DISCOVER}/library/search?query=&limit=&searchTypes=movies|tv&searchProviders=discover&includeMetadata=1
//	online items' details: {METADATA}/library/metadata/<ratingKey>
//
// This client can only read and add. There is deliberately no remove call:
// the watchlist push is add-only, so a title removed in BackTrackarr stays
// on Plex.

const (
	DiscoverURL = "https://discover.provider.plex.tv"
	MetadataURL = "https://metadata.provider.plex.tv"
)

// Discover talks to Plex's online watchlist with the owner's plex.tv token.
type Discover struct {
	DiscoverURL string
	MetadataURL string
	Token       string
	HTTP        *http.Client
	Every       time.Duration // the least time between two requests

	mu       sync.Mutex
	last     time.Time
	Requests int // requests sent, for the per-run cap
}

func NewDiscover(token string) *Discover {
	return &Discover{DiscoverURL: DiscoverURL, MetadataURL: MetadataURL, Token: token,
		HTTP: &http.Client{Timeout: 20 * time.Second}, Every: 500 * time.Millisecond}
}

// pace keeps requests at least d.Every apart (about 2 a second).
func (d *Discover) pace(ctx context.Context) error {
	d.mu.Lock()
	wait := time.Until(d.last.Add(d.Every))
	if wait < 0 {
		wait = 0
	}
	d.last = time.Now().Add(wait)
	d.Requests++
	d.mu.Unlock()
	if wait == 0 {
		return ctx.Err()
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (d *Discover) do(ctx context.Context, method, u string, out any) error {
	if err := d.pace(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Token", d.Token)
	req.Header.Set("X-Plex-Client-Identifier", "backtrackarr")
	req.Header.Set("X-Plex-Product", "BackTrackarr")
	req.Header.Set("X-Plex-Version", model.Version)
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("plex.tv %s: %w", req.URL.Path, ErrUnauthorized)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("plex.tv %s: %s", req.URL.Path, resp.Status)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return fmt.Errorf("plex.tv %s: decode: %w", req.URL.Path, err)
	}
	return nil
}

// OnlineItem is one title in Plex's online catalog.
type OnlineItem struct {
	RatingKey string `json:"ratingKey"`
	GUID      string `json:"guid"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Year      int    `json:"year"`
	Guids     []struct {
		ID string `json:"id"`
	} `json:"Guid"`
}

// Key is the id the watchlist calls use: the ratingKey, or the last part of
// the plex:// guid (plexapi: item.guid.rsplit('/', 1)[-1]).
func (o OnlineItem) Key() string {
	if o.RatingKey != "" {
		return o.RatingKey
	}
	if i := strings.LastIndex(o.GUID, "/"); i >= 0 {
		return o.GUID[i+1:]
	}
	return o.GUID
}

// WatchlistKeys reads the whole online watchlist and returns its items' keys.
func (d *Discover) WatchlistKeys(ctx context.Context) (map[string]bool, error) {
	items, err := d.Watchlist(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, it := range items {
		if k := it.Key(); k != "" {
			out[k] = true
		}
	}
	return out, nil
}

// Watchlist reads the whole online watchlist, with each title's ids.
func (d *Discover) Watchlist(ctx context.Context) ([]OnlineItem, error) {
	var out []OnlineItem
	const size = 100
	for start := 0; ; start += size {
		q := url.Values{"includeCollections": {"1"}, "includeExternalMedia": {"1"}, "includeGuids": {"1"},
			"X-Plex-Container-Start": {strconv.Itoa(start)}, "X-Plex-Container-Size": {strconv.Itoa(size)}}
		var mc struct {
			MediaContainer struct {
				TotalSize int          `json:"totalSize"`
				Metadata  []OnlineItem `json:"Metadata"`
			} `json:"MediaContainer"`
		}
		if err := d.do(ctx, http.MethodGet, d.DiscoverURL+"/library/sections/watchlist/all?"+q.Encode(), &mc); err != nil {
			return nil, err
		}
		out = append(out, mc.MediaContainer.Metadata...)
		if len(mc.MediaContainer.Metadata) < size || (mc.MediaContainer.TotalSize > 0 && start+size >= mc.MediaContainer.TotalSize) {
			return out, nil
		}
	}
}

// IDs are the title's IMDb, TMDB and TVDB ids, where Plex knows them.
func (o OnlineItem) IDs() (imdb string, tmdb, tvdb int) {
	for _, g := range o.Guids {
		k, v, ok := strings.Cut(g.ID, "://")
		if !ok {
			continue
		}
		switch k {
		case "imdb":
			imdb = v
		case "tmdb":
			tmdb, _ = strconv.Atoi(v)
		case "tvdb":
			tvdb, _ = strconv.Atoi(v)
		}
	}
	return
}

// AddToWatchlist adds one title to the owner's Plex watchlist. Adding a title
// that is already there changes nothing.
func (d *Discover) AddToWatchlist(ctx context.Context, key string) error {
	return d.do(ctx, http.MethodPut, d.DiscoverURL+"/actions/addToWatchlist?"+url.Values{"ratingKey": {key}}.Encode(), nil)
}

// Want is a title to find in Plex's online catalog.
type Want struct {
	Kind  string // movie | show
	Title string
	Year  int
	IMDB  string
	TMDB  int
	TVDB  int
}

func (w Want) hasIDs() bool { return w.IMDB != "" || w.TMDB > 0 || w.TVDB > 0 }

// matchesIDs reports whether any of the item's external ids is one of w's.
func (w Want) matchesIDs(o OnlineItem) bool {
	for _, g := range o.Guids {
		id := strings.ToLower(g.ID)
		switch {
		case w.IMDB != "" && id == "imdb://"+strings.ToLower(w.IMDB):
			return true
		case w.TMDB > 0 && id == "tmdb://"+strconv.Itoa(w.TMDB):
			return true
		case w.TVDB > 0 && id == "tvdb://"+strconv.Itoa(w.TVDB):
			return true
		}
	}
	return false
}

func sameTitle(a, b string) bool {
	norm := func(s string) string {
		var sb strings.Builder
		for _, r := range strings.ToLower(s) {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r > 127 {
				sb.WriteRune(r)
			}
		}
		return sb.String()
	}
	return norm(a) == norm(b)
}

// maxDetailLookups is how many search results are opened to read their
// IMDb/TMDB/TVDB ids, when the search didn't include them.
const maxDetailLookups = 3

// Find looks a title up in Plex's online catalog. With IMDb, TMDB or TVDB ids
// the match must share one of them; without ids the title and year must
// match exactly. It returns nil when there is no match.
func (d *Discover) Find(ctx context.Context, w Want) (*OnlineItem, error) {
	types, typ := "movies", "movie"
	if w.Kind == "show" {
		types, typ = "tv", "show"
	}
	q := url.Values{"query": {w.Title}, "limit": {"10"}, "searchTypes": {types}, "searchProviders": {"discover"},
		"includeMetadata": {"1"}, "includeGuids": {"1"}}
	var mc struct {
		MediaContainer struct {
			SearchResults []struct {
				ID           string `json:"id"`
				SearchResult []struct {
					Metadata OnlineItem `json:"Metadata"`
				} `json:"SearchResult"`
			} `json:"SearchResults"`
		} `json:"MediaContainer"`
	}
	if err := d.do(ctx, http.MethodGet, d.DiscoverURL+"/library/search?"+q.Encode(), &mc); err != nil {
		return nil, err
	}
	var cands []OnlineItem
	for _, sr := range mc.MediaContainer.SearchResults {
		if sr.ID != "external" { // as plexapi's searchDiscover
			continue
		}
		for _, r := range sr.SearchResult {
			m := r.Metadata
			if m.Type != typ || m.Key() == "" {
				continue
			}
			if w.Year > 0 && m.Year > 0 && (m.Year < w.Year-1 || m.Year > w.Year+1) {
				continue
			}
			cands = append(cands, m)
		}
	}
	exact := func(m OnlineItem) bool { return sameTitle(m.Title, w.Title) && (w.Year == 0 || m.Year == w.Year) }
	if !w.hasIDs() {
		for i := range cands {
			if exact(cands[i]) {
				return &cands[i], nil
			}
		}
		return nil, nil
	}
	looked := 0
	for i := range cands {
		m := cands[i]
		if len(m.Guids) == 0 && looked < maxDetailLookups {
			looked++
			var det struct {
				MediaContainer struct {
					Metadata []OnlineItem `json:"Metadata"`
				} `json:"MediaContainer"`
			}
			err := d.do(ctx, http.MethodGet, d.MetadataURL+"/library/metadata/"+url.PathEscape(m.Key()), &det)
			if err != nil && err != ErrNotFound {
				return nil, err
			}
			if len(det.MediaContainer.Metadata) > 0 {
				m.Guids = det.MediaContainer.Metadata[0].Guids
			}
		}
		if w.matchesIDs(m) {
			return &m, nil
		}
		// No ids to compare at all: fall back to an exact title and year.
		if len(m.Guids) == 0 && w.Year > 0 && exact(m) {
			return &m, nil
		}
	}
	return nil, nil
}
