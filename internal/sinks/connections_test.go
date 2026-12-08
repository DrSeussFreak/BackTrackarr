package sinks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// rawCall is one request with its body kept as text, for form bodies too.
type rawCall struct {
	Method, Path, Auth, Type string
	Query                    url.Values
	Body                     string
}

// fake answers with reply(r, body) and records every request.
func fake(t *testing.T, reply func(c rawCall) (int, string)) (*httptest.Server, func() []rawCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []rawCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c := rawCall{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"),
			Type: r.Header.Get("Content-Type"), Query: r.URL.Query(), Body: string(b)}
		mu.Lock()
		calls = append(calls, c)
		mu.Unlock()
		code, body := reply(c)
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []rawCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]rawCall(nil), calls...)
	}
}

func jsonBody(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("body %q: %v", s, err)
	}
	return m
}

func emptyStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// ---------- MDBList ----------

func TestMDBListSendHistoryShape(t *testing.T) {
	srv, calls := fake(t, func(rawCall) (int, string) { return 200, `{"updated":{}}` })
	d := &MDBList{BaseURL: srv.URL, Key: "k3y"}
	at := time.Date(2026, 3, 1, 20, 0, 0, 0, time.UTC)
	evs := []model.Event{
		{Media: model.Media{Kind: model.Movie, Title: "Heat", IDs: model.IDs{TMDB: 949, IMDB: "tt0113277"}}, At: at},
		{Media: model.Media{Kind: model.Episode, ShowTitle: "Severance", Season: 1, Episode: 2, ShowIDs: model.IDs{TVDB: 371980}}, At: at},
		{Media: model.Media{Kind: model.Episode, ShowTitle: "Severance", Season: 1, Episode: 3, ShowIDs: model.IDs{TVDB: 371980}}, At: at.Add(time.Hour)},
	}
	if err := d.SendHistory(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 1 || got[0].Method != "POST" || got[0].Path != "/sync/watched" || got[0].Query.Get("apikey") != "k3y" {
		t.Fatalf("calls %+v", got)
	}
	want := map[string]any{
		"movies":   []any{map[string]any{"ids": map[string]any{"tmdb": 949.0, "imdb": "tt0113277"}, "watched_at": "2026-03-01T20:00:00Z"}},
		"episodes": []any{},
		"shows": []any{map[string]any{"ids": map[string]any{"tvdb": 371980.0}, "seasons": []any{map[string]any{"number": 1.0, "episodes": []any{
			map[string]any{"number": 2.0, "watched_at": "2026-03-01T20:00:00Z"},
			map[string]any{"number": 3.0, "watched_at": "2026-03-01T21:00:00Z"},
		}}}}},
	}
	if b := jsonBody(t, got[0].Body); !reflect.DeepEqual(b, want) {
		t.Fatalf("body\n%v\nwant\n%v", b, want)
	}
}

func TestMDBListRatingHalfSteps(t *testing.T) {
	srv, calls := fake(t, func(rawCall) (int, string) { return 200, `{}` })
	d := &MDBList{BaseURL: srv.URL, Key: "k"}
	ev := model.Event{Action: model.ActRate, Rating: 7.3, At: time.Unix(1700000000, 0),
		Media: model.Media{Kind: model.Movie, IDs: model.IDs{TMDB: 949}}}
	if err := d.Send(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 1 || got[0].Path != "/sync/ratings" {
		t.Fatalf("calls %+v", got)
	}
	mv := jsonBody(t, got[0].Body)["movies"].([]any)[0].(map[string]any)
	if mv["rating"] != 7.5 {
		t.Fatalf("rating %v, want 7.5", mv["rating"])
	}
}

func TestMDBListRemoveHistoryPicksPlayIDs(t *testing.T) {
	at := time.Date(2026, 3, 1, 20, 0, 0, 0, time.UTC)
	srv, calls := fake(t, func(c rawCall) (int, string) {
		switch c.Path {
		case "/sync/history/movie/tmdb/949":
			return 200, `{"plays":[{"play_id":1,"watched_at":"2026-03-01T21:00:00Z"},{"play_id":2,"watched_at":"2025-01-01T21:00:00Z"}]}`
		case "/sync/history/show/tmdb/95396":
			return 200, `{"plays":[{"play_id":7,"watched_at":"2026-03-01T20:00:00Z","season_num":1,"episode_num":2},
			  {"play_id":8,"watched_at":"2026-03-01T20:30:00Z","season_num":1,"episode_num":3}]}`
		case "/sync/history/movie/tmdb/5":
			return 404, `{"error":"not found"}`
		}
		return 200, `{}`
	})
	d := &MDBList{BaseURL: srv.URL, Key: "k"}
	evs := []model.Event{
		{Media: model.Media{Kind: model.Movie, IDs: model.IDs{TMDB: 949}}, At: at},
		{Media: model.Media{Kind: model.Episode, Season: 1, Episode: 2, ShowIDs: model.IDs{TMDB: 95396}}, At: at},
		{Media: model.Media{Kind: model.Movie, IDs: model.IDs{TMDB: 5}}, At: at},
		{Media: model.Media{Kind: model.Movie, IDs: model.IDs{IMDB: "tt1"}}, At: at}, // no TMDB id: left alone
	}
	if err := d.RemoveHistory(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	got := calls()
	last := got[len(got)-1]
	if len(got) != 4 || last.Path != "/sync/watched/plays/remove" {
		t.Fatalf("three reads and one remove, got %+v", got)
	}
	if b := jsonBody(t, last.Body); !reflect.DeepEqual(b["play_ids"], []any{1.0, 7.0}) {
		t.Fatalf("play ids %v", b["play_ids"])
	}
}

func TestMDBListErrorsNeverShowKey(t *testing.T) {
	d := &MDBList{BaseURL: "http://127.0.0.1:1", Key: "s3cret-key"}
	err := d.SendHistory(context.Background(), []model.Event{{Media: model.Media{Kind: model.Movie, IDs: model.IDs{TMDB: 1}}}})
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("error %v", err)
	}
}

func TestMDBListWatchlistPages(t *testing.T) {
	srv, _ := fake(t, func(c rawCall) (int, string) {
		if c.Query.Get("cursor") == "" {
			return 200, `{"movies":[{"title":"Heat","mediatype":"movie","release_year":1995,"imdb_id":"tt0113277"}],"shows":[],"pagination":{"next_cursor":"1700000000,5"}}`
		}
		return 200, `{"movies":[],"shows":[{"title":"Severance","mediatype":"show","release_year":2022}],"pagination":{"next_cursor":null}}`
	})
	d := &MDBList{BaseURL: srv.URL, Key: "k"}
	items, err := d.Watchlist(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Title != "Heat" || items[1].MediaType != "show" || len(items[1].Raw) == 0 {
		t.Fatalf("items %+v", items)
	}
}

// ---------- ListenBrainz ----------

func TestListenBrainzSendsOnlyMusic(t *testing.T) {
	srv, calls := fake(t, func(rawCall) (int, string) { return 200, `{"status":"ok"}` })
	l := &ListenBrainz{BaseURL: srv.URL, Token: "tok"}
	if l.Takes(model.Movie) || l.Takes(model.Episode) || !l.Takes(model.Track) {
		t.Fatal("music only")
	}
	tr := model.Media{Kind: model.Track, Title: "Song", ShowTitle: "Artist", Album: "Album", DurationS: 200, Episode: 4}
	ev := model.Event{Action: model.ActWatched, Media: tr, At: time.Now().Add(-time.Minute), Player: "Plexamp"}
	if err := l.Send(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	old := ev
	old.At = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := l.SendHistory(context.Background(), []model.Event{old, {Media: model.Media{Kind: model.Track, Title: "no artist"}}}); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 2 || got[0].Auth != "Token tok" || got[0].Path != "/1/submit-listens" {
		t.Fatalf("calls %+v", got)
	}
	b := jsonBody(t, got[0].Body)
	if b["listen_type"] != "single" {
		t.Fatalf("a fresh play is a single listen: %v", b)
	}
	p := b["payload"].([]any)[0].(map[string]any)
	meta := p["track_metadata"].(map[string]any)
	if meta["artist_name"] != "Artist" || meta["track_name"] != "Song" || meta["release_name"] != "Album" {
		t.Fatalf("meta %v", meta)
	}
	info := meta["additional_info"].(map[string]any)
	if info["duration_ms"] != 200000.0 || info["tracknumber"] != "4" || info["media_player"] != "Plexamp" {
		t.Fatalf("info %v", info)
	}
	h := jsonBody(t, got[1].Body)
	if h["listen_type"] != "import" || len(h["payload"].([]any)) != 1 {
		t.Fatalf("history import: %v", h)
	}
}

func TestListenBrainzRemoveFindsMSID(t *testing.T) {
	at := time.Unix(1700000000, 0)
	srv, calls := fake(t, func(c rawCall) (int, string) {
		switch c.Path {
		case "/1/validate-token":
			return 200, `{"code":200,"valid":true,"user_name":"me"}`
		case "/1/user/me/listens":
			return 200, `{"payload":{"listens":[{"listened_at":1700000000,"recording_msid":"abc","track_metadata":{"track_name":"Song"}},
			 {"listened_at":1699999000,"recording_msid":"zzz","track_metadata":{"track_name":"Song"}}]}}`
		}
		return 200, `{"status":"ok"}`
	})
	l := &ListenBrainz{BaseURL: srv.URL, Token: "tok"}
	ev := model.Event{Media: model.Media{Kind: model.Track, Title: "song", ShowTitle: "Artist"}, At: at}
	if err := l.RemoveHistory(context.Background(), []model.Event{ev}); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 3 || got[1].Query.Get("max_ts") != "1700000001" || got[2].Path != "/1/delete-listen" {
		t.Fatalf("calls %+v", got)
	}
	if b := jsonBody(t, got[2].Body); b["recording_msid"] != "abc" || b["listened_at"] != 1700000000.0 {
		t.Fatalf("delete %v", b)
	}
}

// ---------- AniList and MyAnimeList ----------

// aniFake is an AniList that knows one show, "Frieren" (12 episodes), and
// one list entry for it at progress.
func aniFake(t *testing.T, progress *int) (*httptest.Server, func() []rawCall) {
	return fake(t, func(c rawCall) (int, string) {
		b := jsonBody(t, c.Body)
		q, _ := b["query"].(string)
		vars, _ := b["variables"].(map[string]any)
		switch {
		case strings.Contains(q, "Page("):
			if vars["search"] == "Frieren" {
				return 200, `{"data":{"Page":{"media":[{"id":154587,"idMal":52991,"episodes":12,
				  "title":{"romaji":"Sousou no Frieren","english":"Frieren: Beyond Journey's End"},"synonyms":["Frieren"]}]}}}`
			}
			return 200, `{"data":{"Page":{"media":[{"id":1,"idMal":1,"episodes":26,"title":{"romaji":"Something Else"},"synonyms":[]}]}}}`
		case strings.Contains(q, "mediaListEntry"):
			if *progress < 0 {
				return 200, `{"data":{"Media":{"id":154587,"mediaListEntry":null}}}`
			}
			return 200, `{"data":{"Media":{"id":154587,"mediaListEntry":{"id":99,"progress":` + itoa(*progress) + `,"status":"CURRENT"}}}}`
		case strings.Contains(q, "SaveMediaListEntry"):
			if p, ok := vars["progress"].(float64); ok {
				*progress = int(p)
			}
			return 200, `{"data":{"SaveMediaListEntry":{"id":99}}}`
		case strings.Contains(q, "DeleteMediaListEntry"):
			*progress = -1
			return 200, `{"data":{"DeleteMediaListEntry":{"deleted":true}}}`
		}
		return 400, `{"errors":[{"message":"unknown"}]}`
	})
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func frieren(ep int) model.Media {
	return model.Media{Kind: model.Episode, ShowTitle: "Frieren", Season: 1, Episode: ep}
}

func TestAniListMovesProgressForwardOnly(t *testing.T) {
	progress := 3
	srv, calls := aniFake(t, &progress)
	a := &AniList{BaseURL: srv.URL, Token: "tok", st: emptyStore(t)}
	ctx := context.Background()
	// Episode 2 is behind progress 3: nothing changes. Episode 5 moves it on.
	evs := []model.Event{{Media: frieren(2), At: time.Now()}, {Media: frieren(5), At: time.Now()},
		{Media: model.Media{Kind: model.Episode, ShowTitle: "Breaking Bad", Season: 1, Episode: 1}}}
	if err := a.SendHistory(ctx, evs); err != nil {
		t.Fatal(err)
	}
	if progress != 5 {
		t.Fatalf("progress %d, want 5", progress)
	}
	for _, c := range calls() {
		if strings.Contains(c.Body, "SaveMediaListEntry") && c.Auth != "Bearer tok" {
			t.Fatalf("writes need the token: %+v", c)
		}
	}
	// Finishing the last episode completes it.
	if err := a.Send(ctx, model.Event{Action: model.ActWatched, Media: frieren(12), At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	last := calls()[len(calls())-1]
	if !strings.Contains(last.Body, `"COMPLETED"`) || !strings.Contains(last.Body, `"completedAt"`) {
		t.Fatalf("last episode completes the entry: %s", last.Body)
	}
	// The title match was remembered: one search in all.
	searches := 0
	for _, c := range calls() {
		if strings.Contains(c.Body, "Page(") {
			searches++
		}
	}
	if searches != 2 { // Frieren once, Breaking Bad once
		t.Fatalf("searches %d, want 2", searches)
	}
}

func TestAniListRemoveTakesBackOnlyTheLastEpisode(t *testing.T) {
	progress := 5
	srv, _ := aniFake(t, &progress)
	a := &AniList{BaseURL: srv.URL, Token: "tok", st: emptyStore(t)}
	ctx := context.Background()
	if err := a.RemoveHistory(ctx, []model.Event{{Media: frieren(3)}}); err != nil {
		t.Fatal(err)
	}
	if progress != 5 {
		t.Fatalf("removing an earlier episode changed progress to %d", progress)
	}
	if err := a.RemoveHistory(ctx, []model.Event{{Media: frieren(5)}}); err != nil {
		t.Fatal(err)
	}
	if progress != 4 {
		t.Fatalf("progress %d, want 4", progress)
	}
	if !a.RemovesWholeItem() {
		t.Fatal("AniList can't remove one dated play")
	}
}

func TestAnimeYearKeepsOtherShowsOut(t *testing.T) {
	srv, _ := fake(t, func(c rawCall) (int, string) {
		return 200, `{"data":{"Page":{"media":[{"id":19,"idMal":19,"episodes":74,"seasonYear":2004,"title":{"romaji":"Monster","english":"Monster"},"synonyms":[]}]}}}`
	})
	ctx := context.Background()
	other := model.Media{Kind: model.Episode, ShowTitle: "Monster", Season: 1, Episode: 1, Year: 2022}
	if hit, err := matchAnime(ctx, nil, srv.URL, other); err != nil || hit != nil {
		t.Fatalf("a 2022 show named Monster isn't the 2004 anime: %+v %v", hit, err)
	}
	anime := model.Media{Kind: model.Episode, ShowTitle: "Monster", Season: 1, Episode: 1, Year: 2004}
	if hit, err := matchAnime(ctx, nil, srv.URL, anime); err != nil || hit == nil || hit.AniList != 19 {
		t.Fatalf("hit %+v %v", hit, err)
	}
}

func TestAnimeSeasonTwoMatchesSeasonTitle(t *testing.T) {
	srv, calls := fake(t, func(c rawCall) (int, string) {
		return 200, `{"data":{"Page":{"media":[{"id":7,"idMal":8,"episodes":12,"title":{"romaji":"Mob Psycho 100 II"},"synonyms":["Mob Psycho 100 Season 2"]}]}}}`
	})
	m := model.Media{Kind: model.Episode, ShowTitle: "Mob Psycho 100", Season: 2, Episode: 1}
	hit, err := matchAnime(context.Background(), nil, srv.URL, m)
	if err != nil || hit == nil || hit.AniList != 7 || hit.MAL != 8 {
		t.Fatalf("hit %+v err %v", hit, err)
	}
	if b := jsonBody(t, calls()[0].Body); b["variables"].(map[string]any)["search"] != "Mob Psycho 100 season 2" {
		t.Fatalf("search %v", b["variables"])
	}
}

func TestMALUpdatesAndRemoves(t *testing.T) {
	progress := 3
	ani, _ := aniFake(t, &progress)
	old := aniListAPI
	aniListAPI = ani.URL
	t.Cleanup(func() { aniListAPI = old })

	watched := 3
	srv, calls := fake(t, func(c rawCall) (int, string) {
		if c.Path != "/v2/anime/52991/my_list_status" && c.Path != "/v2/anime/52991" {
			return 404, `{}`
		}
		switch c.Method {
		case "GET":
			return 200, `{"id":52991,"my_list_status":{"status":"watching","num_episodes_watched":` + itoa(watched) + `}}`
		case "PATCH":
			v, _ := url.ParseQuery(c.Body)
			watched = atoi(v.Get("num_watched_episodes"))
			return 200, `{}`
		case "DELETE":
			return 200, `null`
		}
		return 400, `{}`
	})
	st := emptyStore(t)
	if err := st.SetToken(context.Background(), "myanimelist", store.Token{Access: "tok", Refresh: "r", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s := &MAL{ClientID: "cid", APIURL: srv.URL, AuthURL: srv.URL, AppURL: "https://example.com", st: st}
	ctx := context.Background()
	if err := s.SendHistory(ctx, []model.Event{{Media: frieren(6), At: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if watched != 6 {
		t.Fatalf("watched %d, want 6", watched)
	}
	var patch rawCall
	for _, c := range calls() {
		if c.Method == "PATCH" {
			patch = c
		}
	}
	if patch.Type != "application/x-www-form-urlencoded" || patch.Auth != "Bearer tok" || !strings.Contains(patch.Body, "status=watching") {
		t.Fatalf("patch %+v", patch)
	}
	if err := s.RemoveHistory(ctx, []model.Event{{Media: frieren(6)}}); err != nil {
		t.Fatal(err)
	}
	if watched != 5 {
		t.Fatalf("watched %d after removal, want 5", watched)
	}
}

func atoi(s string) int {
	var n int
	_ = json.Unmarshal([]byte(s), &n)
	return n
}

func TestMALSignIn(t *testing.T) {
	srv, calls := fake(t, func(c rawCall) (int, string) {
		return 200, `{"token_type":"Bearer","expires_in":2415600,"access_token":"acc","refresh_token":"ref"}`
	})
	st := emptyStore(t)
	s := &MAL{ClientID: "cid", APIURL: srv.URL, AuthURL: srv.URL, AppURL: "https://example.com", st: st}
	ctx := context.Background()
	dc, err := s.StartAuth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(dc.VerificationURL)
	q := u.Query()
	if u.Path != "/v1/oauth2/authorize" || q.Get("code_challenge_method") != "plain" || len(q.Get("code_challenge")) < 43 ||
		q.Get("redirect_uri") != "https://example.com/sync/myanimelist/callback" {
		t.Fatalf("authorize link %s", dc.VerificationURL)
	}
	if err := s.FinishAuth(ctx, "wrong-state", "code"); err == nil {
		t.Fatal("an unknown state must be refused")
	}
	if err := s.FinishAuth(ctx, q.Get("state"), "the-code"); err != nil {
		t.Fatal(err)
	}
	form, _ := url.ParseQuery(calls()[0].Body)
	if form.Get("code_verifier") != q.Get("code_challenge") || form.Get("grant_type") != "authorization_code" || form.Get("code") != "the-code" {
		t.Fatalf("token request %v", form)
	}
	if ok, _ := s.PollAuth(ctx, dc); !ok {
		t.Fatal("connected after the callback")
	}
	tok, _ := st.GetToken(ctx, "myanimelist")
	if tok.Access != "acc" || tok.Refresh != "ref" {
		t.Fatalf("token %+v", tok)
	}
}
