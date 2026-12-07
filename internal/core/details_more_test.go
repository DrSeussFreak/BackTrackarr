package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestPlexIDs(t *testing.T) {
	raw := []byte(`{"Guid":[{"id":"imdb://tt0106145"},{"id":"tmdb://655"},{"id":"tvdb://71470"},{"id":"plex://show/x"}]}`)
	got := plexIDs(raw)
	if got.IMDB != "tt0106145" || got.TMDB != 655 || got.TVDB != 71470 {
		t.Fatalf("plexIDs = %+v", got)
	}
}

func TestWebLinks(t *testing.T) {
	links := webLinks("tv", model.IDs{IMDB: "tt0106145", TMDB: 655, TVDB: 71470}, "javascript:alert(1)")
	var names []string
	for _, l := range links {
		names = append(names, l.Name)
		if !strings.HasPrefix(l.URL, "https://") {
			t.Errorf("%s: %s", l.Name, l.URL)
		}
	}
	if got := strings.Join(names, ","); got != "IMDb,TMDB,TVDB,Trakt" {
		t.Fatalf("links = %s", got)
	}
	movie := webLinks("movie", model.IDs{TMDB: 603, TVDB: 5}, "https://example.com")
	if len(movie) != 4 || movie[2].Name != "Letterboxd" || movie[3].Name != "Official site" {
		t.Fatalf("movie links = %+v", movie)
	}
}

func TestTMDBExtras(t *testing.T) {
	var d tmdbInfo
	_ = json.Unmarshal([]byte(`{"status":"Ended","number_of_seasons":7,"number_of_episodes":178,"vote_average":8.4,"vote_count":3000,
		"networks":[{"name":"Syndication"}],"created_by":[{"name":"Gene Roddenberry"}],
		"next_episode_to_air":{"name":"Next","air_date":"2027-01-05"},
		"external_ids":{"imdb_id":"tt0092455","tvdb_id":71470},
		"videos":{"results":[{"site":"YouTube","key":"teaser","type":"Teaser"},{"site":"YouTube","key":"main","type":"Trailer","official":true}]}}`), &d)
	var info TitleInfo
	tmdbExtras(&info, "tv", 655, d)
	if info.Network != "Syndication" || info.Seasons != 7 || info.Episodes != 178 || info.Status != "Ended" {
		t.Fatalf("basics: %+v", info)
	}
	if info.IDs.IMDB != "tt0092455" || info.IDs.TVDB != 71470 || info.IDs.TMDB != 655 {
		t.Fatalf("ids: %+v", info.IDs)
	}
	if len(info.Crew) != 1 || info.Crew[0] != "Created by Gene Roddenberry" {
		t.Fatalf("crew: %v", info.Crew)
	}
	if info.Trailer != "https://www.youtube.com/watch?v=main" || info.NextAir != "2027-01-05" {
		t.Fatalf("trailer %q next %q", info.Trailer, info.NextAir)
	}
}

func TestAddExtrasKeepsPlexSummary(t *testing.T) {
	plex := TitleInfo{Summary: "from plex", Poster: "/art/plex/1", From: "Plex", IDs: model.IDs{TMDB: 1}}
	tm := TitleInfo{Summary: "from tmdb", From: "TMDB", Network: "NBC", People: []CastMember{{Name: "A", Role: "B"}}, IDs: model.IDs{IMDB: "tt1"}}
	got := plex.fill(tm).addExtras(tm)
	if got.Summary != "from plex" || got.Network != "NBC" || len(got.People) != 1 || got.IDs.IMDB != "tt1" || got.IDs.TMDB != 1 || got.From != "Plex and TMDB" {
		t.Fatalf("%+v", got)
	}
}
