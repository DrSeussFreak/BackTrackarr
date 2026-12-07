package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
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

// A show whose name matches a newer show on TMDB is found by the TVDB id Plex
// gives, never by the name, and Plex's ids stay on the page.
func TestShowFoundByTVDBNotName(t *testing.T) {
	ctx := context.Background()
	searched := false
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/3/find/72514" && r.URL.Query().Get("external_source") == "tvdb_id":
			io.WriteString(w, `{"tv_results":[{"id":1111}]}`)
		case r.URL.Path == "/3/tv/1111":
			io.WriteString(w, `{"overview":"Classic shorts.","external_ids":{"tvdb_id":72514,"imdb_id":"tt0032390"}}`)
		case strings.HasPrefix(r.URL.Path, "/3/search/"):
			searched = true
			io.WriteString(w, `{"results":[{"id":65763,"name":"Looney Tunes Cartoons"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tmdb.Close()
	cfg := &config.Config{TMDBKey: "k", TMDBURL: tmdb.URL, TMDBImageURL: tmdb.URL, DataDir: t.TempDir()}
	eng, st, _ := testEngine(t, newFakePlex("srvA"), cfg)
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,data,seen_at) VALUES('srvA','20','TV Shows','show','Looney Tunes',?,1)`,
		packForTest(t, `{"summary":"From 1929.","Guid":[{"id":"tvdb://72514"}]}`))
	info := eng.ShowInfo(ctx, "Looney Tunes", 0)
	if searched || info.IDs.TMDB != 1111 || info.IDs.TVDB != 72514 || info.IDs.IMDB != "tt0032390" || info.Summary != "From 1929." {
		t.Fatalf("searched=%v %+v", searched, info.IDs)
	}
}
