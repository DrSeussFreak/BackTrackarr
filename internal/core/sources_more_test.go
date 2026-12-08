package core

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestPullKodiAndMDBList(t *testing.T) {
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jsonrpc":
			if u, p, ok := r.BasicAuth(); !ok || u != "kodi" || p != "pw" {
				http.Error(w, "no", 401)
				return
			}
			var req struct {
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			if req.Method != "VideoLibrary.GetTVShows" {
				f, _ := req.Params["filter"].(map[string]any)
				if f["field"] != "playcount" || f["operator"] != "greaterthan" {
					t.Errorf("%s should ask for watched items only: %v", req.Method, req.Params)
				}
			}
			switch req.Method {
			case "VideoLibrary.GetTVShows":
				io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"limits":{"start":0,"end":1,"total":1},
				 "tvshows":[{"tvshowid":4,"title":"Severance","year":2022,"uniqueid":{"tvdb":"371980","imdb":"tt11280740"}}]}}`)
			case "VideoLibrary.GetMovies":
				io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"limits":{"start":0,"end":2,"total":2},"movies":[
				 {"movieid":1,"title":"Heat","year":1995,"runtime":10200,"playcount":2,"lastplayed":"2024-01-02 20:15:00","uniqueid":{"tmdb":"949","imdb":"tt0113277"}},
				 {"movieid":2,"title":"Never played date","year":2000,"playcount":1,"lastplayed":""}]}}`)
			case "VideoLibrary.GetEpisodes":
				io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"limits":{"start":0,"end":1,"total":1},"episodes":[
				 {"episodeid":9,"title":"Good News About Hell","showtitle":"Severance","tvshowid":4,"season":1,"episode":1,"playcount":1,"lastplayed":"2024-02-03 21:00:00","uniqueid":{"tvdb":"7454012"}}]}}`)
			default:
				io.WriteString(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"Method not found."}}`)
			}
		case "/watchlist/items":
			if r.URL.Query().Get("apikey") != "mdb-key" {
				http.Error(w, `{"error":"bad key"}`, 401)
				return
			}
			io.WriteString(w, `{"movies":[{"title":"Ran","mediatype":"movie","release_year":1985,"imdb_id":"tt0089881"}],"shows":[],"pagination":{"next_cursor":null}}`)
		case "/lists/user":
			io.WriteString(w, `[{"id":42,"name":"Favourites","slug":"favourites","items":1}]`)
		case "/lists/42/items":
			io.WriteString(w, `{"movies":[],"shows":[{"title":"Severance","mediatype":"show","release_year":2022}],"pagination":{}}`)
		default:
			writes++
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{WatchedPercent: 90, TrackerPullUser: "me",
		KodiEnabled: true, KodiURL: srv.URL, KodiUser: "kodi", KodiPassword: "pw",
		MDBListEnabled: true, MDBListKey: "mdb-key", MDBListURL: srv.URL}
	e := New(context.Background(), cfg, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := e.PullHistory(context.Background(), "", func(string) {}); err != nil {
		t.Fatal(err)
	}
	if writes != 0 {
		t.Fatalf("unexpected requests: %d", writes)
	}
	if n := shelfCount(t, st, `SELECT COUNT(*) FROM plays WHERE source='kodi-import'`); n != 2 {
		t.Errorf("kodi plays %d, want 2 (the movie without a date is skipped)", n)
	}
	if n := shelfCount(t, st, `SELECT COUNT(*) FROM media WHERE kind='episode' AND show_tvdb=371980 AND tvdb=7454012`); n != 1 {
		t.Error("the episode should carry its own and its show's ids")
	}
	if n := shelfCount(t, st, `SELECT COUNT(*) FROM media WHERE title='Heat' AND tmdb=949 AND imdb='tt0113277'`); n != 1 {
		t.Error("the movie should carry its ids")
	}
	if n := shelfCount(t, st, `SELECT COUNT(*) FROM import_extras WHERE source='mdblist'`); n != 2 {
		t.Errorf("mdblist records %d, want 2 (watchlist and one list)", n)
	}
	// Importing again adds nothing.
	if err := e.PullHistory(context.Background(), "", func(string) {}); err != nil {
		t.Fatal(err)
	}
	if n := shelfCount(t, st, `SELECT COUNT(*) FROM plays WHERE source='kodi-import'`); n != 2 {
		t.Errorf("re-import changed kodi plays to %d", n)
	}
	if n := shelfCount(t, st, `SELECT COUNT(*) FROM import_extras WHERE source='mdblist'`); n != 2 {
		t.Errorf("re-import changed mdblist records to %d", n)
	}
}

func TestPullKodiWrongPassword(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 401) }))
	defer srv.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{KodiEnabled: true, KodiURL: srv.URL, KodiUser: "kodi", KodiPassword: "secret-pw"}
	e := New(context.Background(), cfg, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	err = e.PullHistory(context.Background(), "kodi", func(string) {})
	if err == nil || err.Error() != "Kodi: Kodi refused the username or password" {
		t.Fatalf("err %v", err)
	}
}
