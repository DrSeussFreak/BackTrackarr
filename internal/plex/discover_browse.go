package plex

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Reading Plex's online catalog for Explore: the owner's watchlist with
// pictures, and a search. Both only read. The endpoints are the ones in
// watchlist.go (python-plexapi's watchlist() and searchDiscover()).

// BrowseItem is an online title with what a card shows.
type BrowseItem struct {
	OnlineItem
	Thumb          string  `json:"thumb"`
	Summary        string  `json:"summary"`
	Rating         float64 `json:"rating"`
	AudienceRating float64 `json:"audienceRating"`
}

// Picture is the poster's address, when Plex gives a whole one.
func (b BrowseItem) Picture() string {
	if strings.HasPrefix(b.Thumb, "https://") {
		return b.Thumb
	}
	return ""
}

// WatchlistPage reads one page (from 1) of the owner's online watchlist,
// newest first.
func (d *Discover) WatchlistPage(ctx context.Context, page, size int) ([]BrowseItem, error) {
	if page < 1 {
		page = 1
	}
	q := url.Values{"includeCollections": {"1"}, "includeExternalMedia": {"1"}, "includeGuids": {"1"}, "sort": {"watchlistedAt:desc"},
		"X-Plex-Container-Start": {strconv.Itoa((page - 1) * size)}, "X-Plex-Container-Size": {strconv.Itoa(size)}}
	var mc struct {
		MediaContainer struct {
			Metadata []BrowseItem `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	if err := d.do(ctx, http.MethodGet, d.DiscoverURL+"/library/sections/watchlist/all?"+q.Encode(), &mc); err != nil {
		return nil, err
	}
	return mc.MediaContainer.Metadata, nil
}

// Search looks a title up in Plex's online catalog. kind is movie or show.
func (d *Discover) Search(ctx context.Context, kind, query string) ([]BrowseItem, error) {
	types, typ := "movies", "movie"
	if kind == "show" {
		types, typ = "tv", "show"
	}
	q := url.Values{"query": {query}, "limit": {"30"}, "searchTypes": {types}, "searchProviders": {"discover"},
		"includeMetadata": {"1"}, "includeGuids": {"1"}}
	var mc struct {
		MediaContainer struct {
			SearchResults []struct {
				ID           string `json:"id"`
				SearchResult []struct {
					Metadata BrowseItem `json:"Metadata"`
				} `json:"SearchResult"`
			} `json:"SearchResults"`
		} `json:"MediaContainer"`
	}
	if err := d.do(ctx, http.MethodGet, d.DiscoverURL+"/library/search?"+q.Encode(), &mc); err != nil {
		return nil, err
	}
	var out []BrowseItem
	for _, sr := range mc.MediaContainer.SearchResults {
		if sr.ID != "external" {
			continue
		}
		for _, r := range sr.SearchResult {
			if r.Metadata.Type == typ && r.Metadata.Key() != "" {
				out = append(out, r.Metadata)
			}
		}
	}
	return out, nil
}
