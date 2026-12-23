package sinks

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Trakt's and Simkl's lists are read with the client id only, in each
// service's own shape, and an error never quotes Simkl's address (which
// holds the client id).
func TestExploreTraktAndSimkl(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/movies/trending":
			if r.Header.Get("trakt-api-key") != "tid" || r.Header.Get("Authorization") != "" || r.URL.Query().Get("page") != "2" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `[{"watchers":1204,"movie":{"title":"Dune","year":2021,"overview":"Sand.","rating":7.79,"votes":90000,
				"ids":{"trakt":287071,"slug":"dune-2021","imdb":"tt1160419","tmdb":438631},"images":{"poster":["walter.trakt.tv/images/movies/dune.jpg.webp"]}}}]`)
		case "/shows/popular":
			io.WriteString(w, `[{"title":"Severance","year":2022,"rating":8.5,"ids":{"trakt":154997,"slug":"severance","imdb":"tt11280740","tmdb":95396,"tvdb":371980}}]`)
		case "/shows/watched/weekly":
			io.WriteString(w, `[{"watcher_count":50000,"show":{"title":"Andor","year":2022,"ids":{"trakt":1,"slug":"andor"}}}]`)
		case "/movies/tt1160419/ratings":
			io.WriteString(w, `{"rating":7.79,"votes":90000}`)
		case "/discover/trending/movies/today_100.json":
			if r.URL.Query().Get("client_id") != "sid" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			io.WriteString(w, `[{"title":"Oppenheimer","release_date":"7/21/2023","url":"/movies/1234/oppenheimer","poster":"12/abc","ids":{"simkl_id":1234,"tmdb":"872585","imdb":"tt15398776"},
				"ratings":{"simkl":{"rating":8.44,"votes":3000}},"watched":812}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	oldT, oldS := traktAPI, simklData
	traktAPI, simklData = srv.URL, srv.URL
	t.Cleanup(func() { traktAPI, simklData = oldT, oldS })
	x := &Explorer{TraktClientID: "tid", SimklClientID: "sid"}
	ctx := context.Background()

	got, err := x.List(ctx, "trakt", "trending", "movie", 2)
	if err != nil || len(got) != 1 {
		t.Fatalf("trakt trending: %v %+v", err, got)
	}
	d := got[0]
	if d.Title != "Dune" || d.Year != 2021 || d.IMDB != "tt1160419" || d.TMDB != 438631 || d.Trakt != 287071 || d.Score != 7.8 ||
		d.Poster != "https://walter.trakt.tv/images/movies/dune.jpg.webp" || d.Note != "1,204 watching now" || d.Link != "https://trakt.tv/movies/dune-2021" {
		t.Fatalf("trakt trending: %+v", d)
	}
	if got, err := x.List(ctx, "trakt", "popular", "show", 1); err != nil || len(got) != 1 || got[0].Title != "Severance" || got[0].TVDB != 371980 || got[0].Note != "" {
		t.Fatalf("trakt popular: %v %+v", err, got)
	}
	if got, err := x.List(ctx, "trakt", "watched", "show", 1); err != nil || len(got) != 1 || got[0].Note != "50,000 people this week" {
		t.Fatalf("trakt most watched: %v %+v", err, got)
	}
	if r, votes, err := x.TraktRating(ctx, "movie", "tt1160419"); err != nil || r != 7.8 || votes != 90000 {
		t.Fatalf("trakt rating: %v %v %v", r, votes, err)
	}

	sm, err := x.List(ctx, "simkl", "trending", "movie", 1)
	if err != nil || len(sm) != 1 {
		t.Fatalf("simkl trending: %v %+v", err, sm)
	}
	o := sm[0]
	if o.Title != "Oppenheimer" || o.Year != 2023 || o.TMDB != 872585 || o.Simkl != 1234 || o.Score != 8.4 ||
		o.Poster != "https://simkl.in/posters/12/abc_m.jpg" || o.Note != "812 watched" || o.Link != "https://simkl.com/movies/1234/oppenheimer" {
		t.Fatalf("simkl trending: %+v", o)
	}

	if p2, err := x.List(ctx, "simkl", "trending", "movie", 2); err != nil || len(p2) != 0 {
		t.Fatalf("past the end of simkl's list: %v %+v", err, p2)
	}

	if _, err := x.List(ctx, "trakt", "nope", "movie", 1); err != ErrNoExplore {
		t.Fatalf("an unknown list: %v", err)
	}
	if _, err := x.List(ctx, "myanimelist", "airing", "movie", 1); err != ErrNoExplore {
		t.Fatalf("a list that has no films: %v", err)
	}
	// Simkl out of reach: the error must not carry the client id.
	simklData = "http://127.0.0.1:1"
	if _, err := x.List(ctx, "simkl", "trending", "movie", 1); err == nil || strings.Contains(err.Error(), "sid") {
		t.Fatalf("simkl down: %v", err)
	}
}
