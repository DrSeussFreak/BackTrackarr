package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// wholeArr is a Sonarr with one show of three aired episodes, one that
// hasn't aired, and a special with no file.
type wholeArr struct {
	mu     sync.Mutex
	status string
	toCome bool // Sonarr lists an episode that hasn't aired
	calls  []string
}

func (f *wholeArr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v3/episode":
		io.WriteString(w, `[{"id":1,"seasonNumber":1,"episodeNumber":1,"episodeFileId":10,"hasFile":true,"airDateUtc":"2020-01-01T00:00:00Z"},
		 {"id":2,"seasonNumber":1,"episodeNumber":2,"episodeFileId":20,"hasFile":true,"airDateUtc":"2020-01-08T00:00:00Z"},
		 {"id":3,"seasonNumber":1,"episodeNumber":3,"episodeFileId":0,"hasFile":false,"airDateUtc":"2020-01-15T00:00:00Z"},
		 `+map[bool]string{true: `{"id":4,"seasonNumber":1,"episodeNumber":4,"episodeFileId":0,"hasFile":false,"airDateUtc":"2999-01-01T00:00:00Z"},`}[f.toCome]+`
		 {"id":5,"seasonNumber":0,"episodeNumber":1,"episodeFileId":0,"hasFile":false,"airDateUtc":"2019-01-01T00:00:00Z"}]`)
	case "GET /api/v3/series/5":
		io.WriteString(w, `{"status":"`+f.status+`","path":"/tv/Andor"}`)
	case "GET /api/v3/tag":
		io.WriteString(w, `[]`)
	default:
		io.WriteString(w, `{}`)
	}
}

func (f *wholeArr) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

func (f *wholeArr) setStatus(s string) {
	f.mu.Lock()
	f.status = s
	f.mu.Unlock()
}

// A show set to go as a whole is removed from Sonarr only once it has ended
// and every aired episode has been watched by everyone; until then nothing
// of it is touched.
// tmdbAgrees stands in for the second opinion, so a test is about Sonarr.
func tmdbAgrees(t *testing.T) {
	t.Helper()
	old := showOverElsewhere
	showOverElsewhere = func(*Engine, context.Context, store.DeleteRule) (bool, string) { return true, "" }
	t.Cleanup(func() { showOverElsewhere = old })
}

func TestWholeShowGoesOnlyWhenFinished(t *testing.T) {
	tmdbAgrees(t)
	arr := &wholeArr{status: "continuing", toCome: true}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	if err := st.SaveDeleteRuleWhole(ctx, "sonarr", 5, []string{"Alex", "Sam"}, false, true, 0); err != nil {
		t.Fatal(err)
	}
	e.SetAutoDelete(ctx, true)
	run := func() string {
		t.Helper()
		said := ""
		if err := e.RunAutoDeleteOnce(ctx, func(s string) { said = s }); err != nil {
			t.Fatal(err)
		}
		return said
	}
	preview := func() *DeletePreview {
		t.Helper()
		p, err := e.PreviewDeletes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Two of three aired episodes watched: nothing is ready, and the watched
	// episodes keep their files because only "whole show" is on.
	for _, u := range []string{"Alex", "Sam"} {
		watch(t, st, u, 1, 3*time.Hour)
		watch(t, st, u, 2, 2*time.Hour)
	}
	watch(t, st, "Alex", 3, time.Hour)
	if p := preview(); len(p.Ready)+len(p.Waiting)+len(p.Skipped) != 0 {
		t.Fatalf("one person hasn't finished: %+v", p)
	}
	// Everyone has now seen everything that aired, but the show is still running.
	watch(t, st, "Sam", 3, time.Hour)
	p := preview()
	if len(p.Ready) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Why != stillRunning {
		t.Fatalf("still running: %+v", p)
	}
	run()
	if got := arr.writes(); len(got) != 0 {
		t.Fatalf("a running show was touched: %v", got)
	}
	// It ends: the whole show is the one thing ready.
	arr.setStatus("ended")
	// Sonarr calls it ended yet still lists an episode to come: it stays.
	if p := preview(); len(p.Ready) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Why != episodesToCome {
		t.Fatalf("an episode is still to come: %+v", p)
	}
	arr.mu.Lock()
	arr.toCome = false
	arr.mu.Unlock()
	p = preview()
	if len(p.Ready) != 1 || !p.Ready[0].Whole || p.Ready[0].Item != WholeShowItem || p.Ready[0].Key != "arr|sonarr|show|5" || p.Ready[0].Path != "/tv/Andor" {
		t.Fatalf("ended and watched: %+v", p.Ready)
	}
	// Someone starts an episode again: it holds.
	m := model.Media{Kind: model.Episode, Title: "Ep 1", ShowTitle: "Andor", Season: 1, Episode: 1, ShowIDs: model.IDs{TVDB: 393189}}
	st.UpsertMedia(ctx, &m)
	st.PutSession(ctx, store.Session{Key: "x", MediaID: m.ID, User: "Sam", State: model.ActStart})
	if p := preview(); len(p.Ready) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Why != stillPlaying {
		t.Fatalf("playing: %+v", p)
	}
	st.DeleteSession(ctx, "x")
	// Kept by hand: it stays.
	e.KeepFile(ctx, "arr|sonarr|show|5", "sonarr", "Andor", WholeShowItem)
	run()
	if got := arr.writes(); len(got) != 0 {
		t.Fatalf("a kept show was touched: %v", got)
	}
	e.AllowFile(ctx, "arr|sonarr|show|5")
	// Now it goes: one call, removing the show with its files.
	if said := run(); !strings.HasPrefix(said, "deleted 1") {
		t.Fatalf("run said %q", said)
	}
	got := arr.writes()
	if len(got) != 1 || !strings.HasPrefix(got[0], "DELETE /api/v3/series/5?") || !strings.Contains(got[0], "deleteFiles=true") || !strings.Contains(got[0], "addImportListExclusion=true") {
		t.Fatalf("delete: %v", got)
	}
	log, _ := st.DeleteLog(ctx, 5)
	if len(log) != 1 || log[0].Item != WholeShowItem || log[0].Status != "deleted" {
		t.Fatalf("history: %+v", log)
	}
	// The title is marked gone here, so the next check has nothing to ask.
	if rules, _ := st.ActiveDeleteRules(ctx); len(rules) != 0 {
		t.Fatalf("rule still active: %+v", rules)
	}
	if p := preview(); len(p.Ready)+len(p.Problems) != 0 {
		t.Fatalf("after: %+v", p)
	}
}

// With both boxes on, watched episodes still go one by one, and when the
// show goes as a whole its remaining files are not deleted a second time.
func TestWholeShowWithEpisodes(t *testing.T) {
	tmdbAgrees(t)
	arr := &wholeArr{status: "ended"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	st.SaveDeleteRuleWhole(ctx, "sonarr", 5, []string{"Alex"}, true, true, 0)
	e.SetAutoDelete(ctx, true)
	watch(t, st, "Alex", 1, 3*time.Hour)
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := arr.writes(); len(got) != 2 || !strings.HasPrefix(got[1], "DELETE /api/v3/episodefile/10") {
		t.Fatalf("first episode: %v", got)
	}
	watch(t, st, "Alex", 2, 2*time.Hour)
	watch(t, st, "Alex", 3, time.Hour)
	p, _ := e.PreviewDeletes(ctx)
	var keys []string
	for _, c := range p.Ready {
		keys = append(keys, c.Key)
	}
	// Delete now, the show first: its files go with it and aren't asked for.
	before := len(arr.writes())
	if err := e.DeleteNow(ctx, []string{"arr|sonarr|show|5"}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	got := arr.writes()[before:]
	if len(got) != 1 || !strings.HasPrefix(got[0], "DELETE /api/v3/series/5?") {
		t.Fatalf("whole show now: %v (ready was %v)", got, keys)
	}
}

// Saving a rule the old way leaves the whole-show choice alone, a movie
// can't have it, and with nobody chosen it switches off.
func TestWholeShowIsSavedWithTheRule(t *testing.T) {
	tmdbAgrees(t)
	e, st := deleteEngine(t, "http://127.0.0.1:1")
	_ = e
	ctx := context.Background()
	whole := func(instance string, id int64) bool {
		t.Helper()
		rows, err := st.CatalogTitles(ctx, store.TitleFilter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Instance == instance && r.ArrID == id {
				return r.WholeSeries
			}
		}
		t.Fatal("title not listed")
		return false
	}
	st.SaveDeleteRuleWhole(ctx, "sonarr", 5, []string{"Alex"}, false, true, 30)
	if !whole("sonarr", 5) {
		t.Fatal("not saved")
	}
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"Alex"}, true, 10)
	if !whole("sonarr", 5) {
		t.Fatal("a plain save cleared it")
	}
	if rows, _ := st.CatalogTitles(ctx, store.TitleFilter{OnlyOn: true}); len(rows) != 1 {
		t.Fatalf("only-on filter: %+v", rows)
	}
	st.SaveDeleteRuleWhole(ctx, "radarr", 7, []string{"Alex"}, true, true, 10)
	if whole("radarr", 7) {
		t.Fatal("a movie has no whole show")
	}
	st.SaveDeleteRule(ctx, "sonarr", 5, nil, true, 10)
	if whole("sonarr", 5) {
		t.Fatal("nobody chosen should switch it off")
	}
}

// Sonarr's word alone never removes a show: TMDB must also say it is over,
// and when TMDB can't be asked the show stays.
func TestWholeShowNeedsASecondSourceToAgree(t *testing.T) {
	answer := `{"status":"Returning Series","in_production":true,"next_episode_to_air":null}`
	var mu sync.Mutex
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if answer == "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, answer)
	}))
	defer tmdb.Close()
	arr := &wholeArr{status: "ended"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	if err := st.SaveDeleteRuleWhole(ctx, "sonarr", 5, []string{"Alex"}, false, true, 0); err != nil {
		t.Fatal(err)
	}
	e.SetAutoDelete(ctx, true)
	for ep := 1; ep <= 3; ep++ {
		watch(t, st, "Alex", ep, time.Hour)
	}
	rule, err := st.DeleteRuleOf(ctx, "sonarr", 5)
	if err != nil {
		t.Fatal(err)
	}
	rule.TMDB = 83867
	why := func() string {
		t.Helper()
		_, w := e.tmdbShowOver(ctx, rule)
		return w
	}
	if w := why(); !strings.Contains(w, "TMDB key") {
		t.Fatalf("no key: %q", w)
	}
	// With no key the show is skipped, not deleted.
	p, err := e.PreviewDeletes(ctx)
	if err != nil || len(p.Ready) != 0 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0].Why, "TMDB key") {
		t.Fatalf("without a second source it stays: %+v %v", p, err)
	}
	e.cfg.TMDBKey, e.cfg.TMDBURL = "k", tmdb.URL
	set := func(a string) { mu.Lock(); answer = a; mu.Unlock() }
	for a, want := range map[string]string{
		`{"status":"Returning Series","in_production":true,"next_episode_to_air":null}`: "Returning Series",
		`{"status":"Ended","in_production":true}`:                                       "in production",
		`{"status":"Ended","in_production":false,"next_episode_to_air":{"id":1}}`:       "another episode",
		`{"status":"In Production"}`:                                                    "In Production",
		"":                                                                              "couldn't be asked",
	} {
		set(a)
		if w := why(); !strings.Contains(w, want) {
			t.Errorf("%s: %q, want %q", a, w, want)
		}
	}
	for _, a := range []string{`{"status":"Ended","in_production":false,"next_episode_to_air":null}`, `{"status":"Canceled","in_production":false}`} {
		set(a)
		if ok, w := e.tmdbShowOver(ctx, rule); !ok {
			t.Errorf("%s should count as over: %q", a, w)
		}
	}
	if got := arr.writes(); len(got) != 0 {
		t.Fatalf("nothing should have been deleted: %v", got)
	}
}
