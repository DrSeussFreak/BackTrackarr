package sinks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

type call struct {
	Method, Path string
	Query        url.Values
	Body         map[string]any
	Auth         string
}

// recorder serves canned bodies by path and records every request.
func recorder(t *testing.T, replies map[string]string) (*httptest.Server, func() []call) {
	t.Helper()
	var mu sync.Mutex
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := call{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Auth: r.Header.Get("Authorization")}
		_ = json.NewDecoder(r.Body).Decode(&c.Body)
		mu.Lock()
		calls = append(calls, c)
		mu.Unlock()
		w.Header().Set("X-Pagination-Page-Count", "1")
		if b, ok := replies[r.URL.Path]; ok {
			w.Write([]byte(b))
			return
		}
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []call {
		mu.Lock()
		defer mu.Unlock()
		return append([]call(nil), calls...)
	}
}

func tokenStore(t *testing.T, sink string) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetToken(context.Background(), sink, store.Token{Access: "tok"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestTraktRemoveHistorySendsOnlyMatchingPlayIDs(t *testing.T) {
	at := time.Date(2026, 3, 1, 20, 0, 0, 0, time.UTC)
	// Trakt's history around the plays: the movie twice (one a year later is
	// outside the window, so the API wouldn't return it), the episode, and
	// other titles that must stay.
	history := `[
	 {"id": 11, "watched_at": "2026-03-01T20:05:00Z", "type": "movie", "movie": {"title": "Heat", "ids": {"trakt": 1, "tmdb": 949}}},
	 {"id": 12, "watched_at": "2026-03-01T20:10:00Z", "type": "movie", "movie": {"title": "Other", "ids": {"trakt": 2, "tmdb": 5}}},
	 {"id": 13, "watched_at": "2026-03-01T21:00:00Z", "type": "episode", "episode": {"season": 1, "number": 2, "ids": {"trakt": 99}}, "show": {"title": "Severance", "ids": {"tvdb": 371980}}},
	 {"id": 14, "watched_at": "2026-03-01T21:30:00Z", "type": "episode", "episode": {"season": 1, "number": 3, "ids": {"trakt": 100}}, "show": {"title": "Severance", "ids": {"tvdb": 371980}}},
	 {"id": 15, "watched_at": "2026-03-02T05:00:00Z", "type": "movie", "movie": {"title": "Heat", "ids": {"trakt": 1, "tmdb": 949}}}
	]`
	srv, calls := recorder(t, map[string]string{"/sync/history": history})
	old := traktAPI
	traktAPI = srv.URL
	t.Cleanup(func() { traktAPI = old })

	tr := &Trakt{ClientID: "cid", Secret: "sec", st: tokenStore(t, "trakt")}
	evs := []model.Event{
		{Media: model.Media{Kind: model.Movie, Title: "Heat", IDs: model.IDs{TMDB: 949}}, At: at},
		{Media: model.Media{Kind: model.Episode, ShowTitle: "Severance", Season: 1, Episode: 2, ShowIDs: model.IDs{TVDB: 371980}}, At: at.Add(time.Hour)},
	}
	if err := tr.RemoveHistory(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 2 {
		t.Fatalf("want one history read and one remove, got %+v", got)
	}
	read := got[0]
	if read.Method != "GET" || read.Path != "/sync/history" || read.Auth != "Bearer tok" {
		t.Fatalf("read: %+v", read)
	}
	if read.Query["start_at"][0] != "2026-03-01T17:00:00Z" || read.Query["end_at"][0] != "2026-03-02T00:00:00Z" {
		t.Fatalf("one window around both plays: %v", read.Query)
	}
	rm := got[1]
	if rm.Method != "POST" || rm.Path != "/sync/history/remove" {
		t.Fatalf("remove: %+v", rm)
	}
	want := map[string]any{"ids": []any{11.0, 13.0}}
	if !reflect.DeepEqual(rm.Body, want) {
		t.Fatalf("remove body %v, want %v", rm.Body, want)
	}
}

func TestTraktRemoveHistoryNothingFound(t *testing.T) {
	srv, calls := recorder(t, map[string]string{"/sync/history": `[]`})
	old := traktAPI
	traktAPI = srv.URL
	t.Cleanup(func() { traktAPI = old })
	tr := &Trakt{ClientID: "cid", Secret: "sec", st: tokenStore(t, "trakt")}
	evs := []model.Event{{Media: model.Media{Kind: model.Movie, IDs: model.IDs{TMDB: 1}}, At: time.Unix(1700000000, 0)},
		{Media: model.Media{Kind: model.Movie, IDs: model.IDs{TMDB: 1}}, At: time.Unix(1800000000, 0)}}
	if err := tr.RemoveHistory(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 2 || got[0].Method != "GET" || got[1].Method != "GET" {
		t.Fatalf("plays far apart are read separately, and nothing found means no remove: %+v", got)
	}
}

func TestSimklRemoveHistoryPayload(t *testing.T) {
	srv, calls := recorder(t, nil)
	old := simklAPI
	simklAPI = srv.URL
	t.Cleanup(func() { simklAPI = old })
	sk := &Simkl{ClientID: "cid", st: tokenStore(t, "simkl")}
	evs := []model.Event{
		{Media: model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949, IMDB: "tt0113277"}}, At: time.Unix(1700000000, 0)},
		{Media: model.Media{Kind: model.Episode, ShowTitle: "Severance", Season: 1, Episode: 2, ShowIDs: model.IDs{TVDB: 371980}}, At: time.Unix(1700000000, 0)},
		{Media: model.Media{Kind: model.Movie, Title: "No ids"}, At: time.Unix(1700000000, 0)},
	}
	if err := sk.RemoveHistory(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 1 || got[0].Method != "POST" || got[0].Path != "/sync/history/remove" || got[0].Query.Get("client_id") != "cid" || got[0].Auth != "Bearer tok" {
		t.Fatalf("calls: %+v", got)
	}
	want := map[string]any{
		"movies": []any{map[string]any{"title": "Heat", "year": 1995.0, "ids": map[string]any{"tmdb": 949.0, "imdb": "tt0113277"}}},
		"shows": []any{map[string]any{"title": "Severance", "ids": map[string]any{"tvdb": 371980.0},
			"seasons": []any{map[string]any{"number": 1.0, "episodes": []any{map[string]any{"number": 2.0}}}}}},
	}
	if !reflect.DeepEqual(got[0].Body, want) {
		t.Fatalf("body %v\nwant %v", got[0].Body, want)
	}
	if !sk.RemovesWholeItem() {
		t.Fatal("Simkl can't remove a single play")
	}
}

func TestWebhookRemoveHistory(t *testing.T) {
	srv, calls := recorder(t, nil)
	w := &Webhook{N: 1, URL: srv.URL + "/hook"}
	evs := []model.Event{{Action: "removed", Media: model.Media{Kind: model.Movie, Title: "Heat"}, At: time.Unix(1700000000, 0)}}
	if err := w.RemoveHistory(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 1 || got[0].Body["event"] != "removed" || len(got[0].Body["items"].([]any)) != 1 {
		t.Fatalf("calls: %+v", got)
	}
}
