package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A show can always keep its newest episodes, watched or not. A double
// episode is one file, so it counts once.
func TestAutoDeleteKeepsTheNewest(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	for ep := 1; ep <= 4; ep++ { // files 10, 20 and 30 (episodes 3 and 4)
		watch(t, st, "Alex", ep, 72*time.Hour)
	}
	ready := func() string {
		t.Helper()
		p, err := e.PreviewDeletes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range p.Ready {
			out = append(out, c.Item)
		}
		return strings.Join(sorted(out), ",")
	}
	// Setting the number alone switches nothing on.
	if err := st.SetDeleteKeepLast(ctx, "sonarr", 5, 2); err != nil {
		t.Fatal(err)
	}
	if got := ready(); got != "" {
		t.Fatal("a number alone deletes:", got)
	}
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"Alex"}, true, 0)
	if r, _ := st.DeleteRuleOf(ctx, "sonarr", 5); r.KeepLast != 2 || !r.Enabled {
		t.Fatalf("saving the rule lost the number: %+v", r)
	}
	if got := ready(); got != "S01E01" {
		t.Fatal("the newest two files stay:", got)
	}
	if p, _ := e.PreviewDeletes(ctx); len(p.Newest) != 2 || p.Newest[0].Item != "S01E02" || !strings.Contains(p.Newest[0].Why, "newest 2") {
		t.Fatalf("what stays should be listed: %+v", p.Newest)
	}
	e.SetAutoDelete(ctx, true)
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(arr.writes(), ","); got != "PUT /api/v3/episode/monitor,DELETE /api/v3/episodefile/10" {
		t.Fatal("only episode 1 goes:", got)
	}
	st.SetDeleteKeepLast(ctx, "sonarr", 5, 99)
	if got := ready(); got != "" {
		t.Fatal("more than there are keeps all:", got)
	}
	st.SetDeleteKeepLast(ctx, "sonarr", 5, 0)
	if got := ready(); got != "S01E01,S01E02,S01E03+S01E04" {
		t.Fatal("0 keeps none:", got)
	}
	if st.SetDeleteKeepLast(ctx, "sonarr", 5, -1) == nil || st.SetDeleteKeepLast(ctx, "radarr", 7, 3) == nil {
		t.Error("a bad number, or a movie, was taken")
	}
}

func sorted(v []string) []string {
	for i := range v {
		for j := i + 1; j < len(v); j++ {
			if v[j] < v[i] {
				v[i], v[j] = v[j], v[i]
			}
		}
	}
	return v
}

// With it switched on, what's in a playlist someone made stays, and when
// Plex can't say what is in them, everything stays.
func TestAutoDeleteKeepsPlaylists(t *testing.T) {
	ctx := context.Background()
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	f := newFakePlex("srvA") // Heat (10) is in the playlist "Heist night"
	f.items["10"]["viewCount"] = 1
	cfg := &config.Config{Arr: []config.ArrInstance{{Kind: "radarr", Name: "radarr", URL: srv.URL, APIKey: "k"}}}
	e, st, _ := testEngine(t, f, cfg)
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 949, Data: []byte(`{}`)})
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,year,guid,data,seen_at) VALUES('srvA','10','Movies','movie','Heat',1995,'plex://movie/heat',?,1)`, packForTest(t, `{}`))
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}, PlexGUID: "plex://movie/heat"}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "alice", time.Now().Add(-72*time.Hour), "test", "", false)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"alice"}, true, 0)
	rule, _ := st.DeleteRuleOf(ctx, "radarr", 7)
	look := func() (*DeletePreview, []DeleteCandidate) {
		t.Helper()
		p, err := e.PreviewDeletes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		w, err := e.TitleWaiting(ctx, rule)
		if err != nil {
			t.Fatal(err)
		}
		return p, w
	}
	e.SetAutoDeleteOptions(ctx, DeleteOptions{})
	if p, w := look(); len(p.Ready) != 1 || len(w) != 1 || w[0].Key != p.Ready[0].Key {
		t.Fatalf("switched off, playlists change nothing: %+v %+v", p, w)
	}
	e.SetAutoDeleteOptions(ctx, DeleteOptions{KeepInPlaylists: true})
	if p, w := look(); len(p.Ready) != 0 || len(w) != 0 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0].Why, "Heist night") {
		t.Fatalf("in a playlist: %+v %+v", p, w)
	}
	// Plex answers, but not about playlists.
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/playlists") {
			http.Error(w, "no", 500)
			return
		}
		f.ServeHTTP(w, r)
	}))
	defer broken.Close()
	listedCache.Lock()
	listedCache.l = nil
	listedCache.Unlock()
	us, err := e.PlexUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range us {
		u.Client.BaseURL = broken.URL
	}
	if p, w := look(); len(p.Ready) != 0 || len(w) != 0 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0].Why, "stays for now") {
		t.Fatalf("not known, so kept: %+v %+v", p, w)
	}
	e.SetAutoDelete(ctx, true)
	e.RunAutoDeleteOnce(ctx, func(string) {})
	if got := arr.writes(); len(got) != 0 {
		t.Fatal("deleted:", got)
	}
}

func TestNewestFilesOrder(t *testing.T) {
	got := newestFiles(map[int64]airing{1: {0, 1, 9}, 2: {0, 2, 1}, 3: {0, 1, 10}}, 2)
	if len(got) != 2 || !got[2] || !got[3] {
		t.Fatal(got)
	}
}
