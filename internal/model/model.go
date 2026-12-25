// Package model holds the types shared across the app.
package model

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// Version is set at build time (-ldflags "-X .../internal/model.Version=v1.2.3").
var Version = "0.2.0-dev"

const (
	Movie   = "movie"
	Episode = "episode"
	Track   = "track" // music: ShowTitle is the artist, Album the album, Season the disc, Episode the track number
)

// Event actions.
const (
	ActStart   = "start"
	ActPause   = "pause"
	ActStop    = "stop"
	ActWatched = "watched"
	// ActHidden is a session state only: the user ended it on Now Playing while
	// the source may still be playing it.
	ActHidden = "hidden"
	ActRate   = "rate"
)

type IDs struct {
	IMDB  string `json:"imdb,omitempty"`
	TMDB  int    `json:"tmdb,omitempty"`
	TVDB  int    `json:"tvdb,omitempty"`
	Trakt int    `json:"trakt,omitempty"`
	MBID  string `json:"mbid,omitempty"` // MusicBrainz, for tracks
}

func (i IDs) Empty() bool {
	return i.IMDB == "" && i.TMDB == 0 && i.TVDB == 0 && i.Trakt == 0 && i.MBID == ""
}

// Differs reports whether i and o are the ids of two different items: they
// have a service in common, and no service gives them the same id.
func (i IDs) Differs(o IDs) bool {
	same := i.IMDB != "" && i.IMDB == o.IMDB || i.TMDB != 0 && i.TMDB == o.TMDB || i.TVDB != 0 && i.TVDB == o.TVDB || i.Trakt != 0 && i.Trakt == o.Trakt
	common := i.IMDB != "" && o.IMDB != "" || i.TMDB != 0 && o.TMDB != 0 || i.TVDB != 0 && o.TVDB != 0 || i.Trakt != 0 && o.Trakt != 0
	return common && !same
}

// Merge fills fields of i that are empty with values from o.
func (i *IDs) Merge(o IDs) {
	if i.IMDB == "" {
		i.IMDB = o.IMDB
	}
	if i.TMDB == 0 {
		i.TMDB = o.TMDB
	}
	if i.TVDB == 0 {
		i.TVDB = o.TVDB
	}
	if i.Trakt == 0 {
		i.Trakt = o.Trakt
	}
	if i.MBID == "" {
		i.MBID = o.MBID
	}
}

// Strings returns the external (non-trakt) ids as strings.
func (i IDs) Strings() map[string]string {
	m := map[string]string{}
	if i.IMDB != "" {
		m["imdb"] = i.IMDB
	}
	if i.TMDB != 0 {
		m["tmdb"] = strconv.Itoa(i.TMDB)
	}
	if i.TVDB != 0 {
		m["tvdb"] = strconv.Itoa(i.TVDB)
	}
	return m
}

// Media is a movie, a single episode, or a music track.
type Media struct {
	ID        int64  `json:"id,omitempty"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Year      int    `json:"year,omitempty"`
	ShowTitle string `json:"show_title,omitempty"`
	Album     string `json:"album,omitempty"`
	Season    int    `json:"season"`
	Episode   int    `json:"episode"`
	DurationS int    `json:"duration_s,omitempty"`
	IDs       IDs    `json:"ids"`
	ShowIDs   IDs    `json:"show_ids"`
	PlexGUID  string `json:"plex_guid,omitempty"`
	PlexKey   string `json:"plex_key,omitempty"`
	Aired     string `json:"-"` // the day it aired (2006-01-02), when Plex just said so; not stored
}

// BeforeAiring reports whether a play is from well before the day something
// aired (2006-01-02, or longer), so it can't have been a play of it. A month's
// margin allows for early copies and dates that are a little off.
func BeforeAiring(watched int64, aired string) bool {
	if watched <= 0 || len(aired) < 10 {
		return false
	}
	t, err := time.Parse("2006-01-02", aired[:10])
	return err == nil && watched < t.AddDate(0, 0, -30).Unix()
}

func (m Media) Display() string {
	if m.Kind == Track {
		if m.Album != "" {
			return fmt.Sprintf("%s · %s · %s", m.ShowTitle, m.Album, m.Title)
		}
		return fmt.Sprintf("%s · %s", m.ShowTitle, m.Title)
	}
	if m.Kind == Episode {
		return fmt.Sprintf("%s · S%02dE%02d · %s", m.ShowTitle, m.Season, m.Episode, m.Title)
	}
	if m.Year > 0 {
		return fmt.Sprintf("%s (%d)", m.Title, m.Year)
	}
	return m.Title
}

// Event is one normalized playback event.
type Event struct {
	Action   string          `json:"action"`
	Media    Media           `json:"media"`
	User     string          `json:"user"`
	Owner    bool            `json:"owner"`
	Player   string          `json:"player,omitempty"`
	Product  string          `json:"product,omitempty"` // the player app, e.g. "Plezy"; only live Plex sessions say
	Progress float64         `json:"progress"`
	Rating   float64         `json:"rating,omitempty"`
	At       time.Time       `json:"at"`
	Source   string          `json:"source"`
	Private  bool            `json:"private,omitempty"` // from a private library: stored, never sent
	Raw      json.RawMessage `json:"raw,omitempty"`     // original Plex webhook JSON, used only by relay sinks
}
