package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A waiting request that still shows an IMDb id gets its title's name; an
// answered one, an access request and a plain name are left alone.
func TestWaitingLinkRequestsGetNames(t *testing.T) {
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/find/tt0113277" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"movie_results":[{"title":"Heat","release_date":"1995-12-15"}],"tv_results":[]}`))
	}))
	defer tmdb.Close()
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{AdminUser: "admin", TMDBKey: "k", TMDBURL: tmdb.URL, DataDir: t.TempDir()}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log)
	ctx := context.Background()
	add := func(kind, title string) int64 {
		id, err := st.AddRequest(ctx, store.Request{User: "sam", Kind: kind, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	want := map[int64][2]string{}
	want[add("title", "tt0113277")] = [2]string{"Heat (1995)", "tt0113277"}
	want[add("title", "Ronin (1998)")] = [2]string{"Ronin (1998)", ""}
	want[add("title", "tt9999999")] = [2]string{"tt9999999", ""} // TMDB doesn't know it
	want[add("access", "tt0113277")] = [2]string{"tt0113277", ""}
	done := add("title", "tt0113277")
	want[done] = [2]string{"tt0113277", ""}
	if _, err := st.DecideRequest(ctx, done, "denied", "", "admin"); err != nil {
		t.Fatal(err)
	}
	s.nameLinkRequests(ctx)
	s.nameLinkRequests(ctx) // again changes nothing
	for id, w := range want {
		if r, err := st.GetRequest(ctx, id); err != nil || r.Title != w[0] || r.Detail != w[1] {
			t.Errorf("request %d is %+v, %v; want %v", id, r, err, w)
		}
	}
}
