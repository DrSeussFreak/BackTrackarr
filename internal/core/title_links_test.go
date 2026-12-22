package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func TestReadTitleLinks(t *testing.T) {
	for in, want := range map[string]linkedRef{
		"tt0113277": {site: "imdb", id: "tt0113277"},
		"https://www.imdb.com/title/tt0113277/?ref_=ext_shr_lnk": {site: "imdb", id: "tt0113277"},
		"m.imdb.com/title/tt0113277":                             {site: "imdb", id: "tt0113277"},
		"Please add https://www.themoviedb.org/movie/949-heat.":  {site: "tmdb", id: "949", kind: "movie", name: "Heat"},
		"https://tmdb.org/tv/95396":                              {site: "tmdb", id: "95396", kind: "tv"},
		"https://thetvdb.com/?tab=series&id=371980":              {site: "tvdb", id: "371980", kind: "tv"},
		"https://www.thetvdb.com/dereferrer/series/371980":       {site: "tvdb", id: "371980", kind: "tv"},
		"https://thetvdb.com/series/the-west-wing":               {site: "tvdb", kind: "tv", name: "The West Wing"},
	} {
		u, _ := findLink(in)
		if u == nil {
			t.Fatalf("%q: no link found", in)
		}
		if got, ok := readLink(u); !ok || got != want {
			t.Errorf("%q: %+v %v, want %+v", in, got, ok, want)
		}
	}
	for _, in := range []string{"Heat (1995)", "https://example.com/title/tt0113277", "https://imdb.com.example.com/title/tt0113277", "http://127.0.0.1/movie/949"} {
		if u, _ := findLink(in); u != nil {
			t.Errorf("%q was taken for a link: %v", in, u)
		}
	}
}

func TestTitleFromLink(t *testing.T) {
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/3/find/tt0113277" && r.URL.Query().Get("external_source") == "imdb_id":
			w.Write([]byte(`{"movie_results":[{"title":"Heat","release_date":"1995-12-15"}],"tv_results":[]}`))
		case r.URL.Path == "/3/find/371980" && r.URL.Query().Get("external_source") == "tvdb_id":
			w.Write([]byte(`{"movie_results":[],"tv_results":[{"name":"Severance","first_air_date":"2022-02-17"}]}`))
		case r.URL.Path == "/3/tv/95396":
			w.Write([]byte(`{"name":"Severance","first_air_date":"2022-02-17"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tmdb.Close()
	eng, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TMDBKey: "k", TMDBURL: tmdb.URL, DataDir: t.TempDir()})
	ctx := context.Background()
	for in, want := range map[string]string{
		"https://www.imdb.com/title/tt0113277/":         "Heat (1995)",
		"tt0113277":                                     "Heat (1995)",
		"https://thetvdb.com/?tab=series&id=371980":     "Severance (2022)",
		"https://www.themoviedb.org/tv/95396-severance": "Severance (2022)",
		"https://thetvdb.com/series/the-west-wing":      "The West Wing", // no id in it: the name from the address
		"https://www.themoviedb.org/movie/1-unknown":    "Unknown",       // TMDB doesn't know it
		"Heat (1995)": "",
	} {
		name, link := eng.TitleFromLink(ctx, in)
		if name != want || (link == "") != (in == "Heat (1995)") {
			t.Errorf("%q: %q (link %q), want %q", in, name, link, want)
		}
	}

	// A short link is followed, but only to the same few sites.
	old := linkClient.Transport
	defer func() { linkClient.Transport = old }()
	var asked []string
	linkClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.String())
		to := map[string]string{"https://imdb.to/abc": "https://www.imdb.com/title/tt0113277/", "https://imdb.to/evil": "https://example.com/title/tt0113277/"}[r.URL.String()]
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {to}}, Body: http.NoBody, Request: r}, nil
	})
	if name, _ := eng.TitleFromLink(ctx, "imdb.to/abc"); name != "Heat (1995)" {
		t.Errorf("short link: %q", name)
	}
	if name, link := eng.TitleFromLink(ctx, "https://imdb.to/evil"); name != "" || link == "" {
		t.Errorf("a short link leading elsewhere gave %q", name)
	}
	for _, a := range asked {
		if u, _ := url.Parse(a); !strings.HasSuffix(u.Hostname(), "imdb.to") {
			t.Errorf("fetched %s", a)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
