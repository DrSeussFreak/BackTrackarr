package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// When Sonarr has its own copy of an episode, the .ts recording of it goes
// once it has been watched; an unwatched recording never goes.
func TestRecordingsReplacedBySonarr(t *testing.T) {
	arr := &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Season 1/Andor - S01E01.mkv"},{"id":20,"path":"/tv/Andor/Season 1/Andor - S01E02.mkv"},
		{"id":30,"path":"/dvr/Andor (2022)/Season 1/Andor (2022) - S01E03.ts"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	// Plex: a1 watched, a4 not watched.
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"a1","type":"episode","viewCount":1},{"ratingKey":"a4","type":"episode","viewCount":0}]}}`))
	}))
	defer px.Close()
	e.plex = plex.NewClient(px.URL, "x")
	ctx := context.Background()
	st.DB.Exec(`UPDATE arr_items SET path='/tv/Andor' WHERE instance='sonarr' AND arr_id=5`)
	add := func(key, file string, ep int) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,file,seen_at)
			VALUES('srv',?,'9','DVR','episode','x','Andor (2022)',1,?,?,1)`, key, ep, file); err != nil {
			t.Fatal(err)
		}
	}
	add("a1", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts", 1) // Sonarr has an .mkv: goes
	add("a3", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E03.ts", 3) // Sonarr's copy IS this file: stays
	add("a4", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E04.ts", 4) // Sonarr has nothing for it (no file id 30... E4 shares 30): see below
	add("a5", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E05.ts", 5) // Sonarr has no file: stays
	add("a2", "/tv/Andor/Season 1/Andor - S01E02.mkv", 2)               // not a recording: never
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}})

	got, problems := e.replacedRecordings(ctx)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	keys := map[string]bool{}
	for _, c := range got {
		keys[c.PlexKey] = true
		if !c.Replaced || c.Note == "" {
			t.Errorf("%s should say why it goes", c.PlexKey)
		}
	}
	// E03 and E04 share Sonarr's file 30, which is the E03 recording itself;
	// E04 would go, but nobody has watched it.
	if !keys["a1"] || keys["a3"] || keys["a5"] || keys["a2"] || keys["a4"] || len(keys) != 1 {
		t.Fatalf("replaced recordings: %v", keys)
	}
	// Turned off: nothing.
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, NoReplace: true})
	if got, _ := e.replacedRecordings(ctx); len(got) != 0 {
		t.Fatalf("turned off: %+v", got)
	}
	_ = store.Recording{}
}

// A recording Plex no longer has is already gone: not a failure, no alert,
// and it isn't asked about again.
func TestRecordingAlreadyGoneIsNotAFailure(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	defer px.Close()
	e.plex = plex.NewClient(px.URL, "x")
	ctx := context.Background()
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,file,seen_at)
		VALUES('srv','g3','9','DVR','episode','x','Ghosts',6,3,'/dvr/Ghosts/Season 6/Ghosts - S06E03.ts',1)`)
	err := e.deleteRecording(ctx, DeleteCandidate{FromPlex: true, PlexKey: "g3", Title: "Ghosts", Item: "S06E03"})
	if err != errAlreadyGone {
		t.Fatalf("err: %v", err)
	}
	var gone int
	st.DB.QueryRow(`SELECT COUNT(*) FROM plex_items WHERE rating_key='g3' AND deleted_at IS NOT NULL`).Scan(&gone)
	if gone != 1 {
		t.Fatal("the archive should now know it is gone")
	}
}

// A failed delete is reported once, then tried again hourly without a new
// alert; Run now tries at once.
func TestFailedDeleteReportedOnce(t *testing.T) {
	arr := &fakeArr{tags: "[]", fail: "DELETE /api/v3/moviefile/70"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetAutoDelete(ctx, true)
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "Alex", time.Now().Add(-2*time.Hour), "test", "", false)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex"}, true, 0)
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err == nil {
		t.Fatal("the first failure is reported")
	}
	n := len(arr.writes())
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err != nil {
		t.Fatalf("the next check reported it again: %v", err)
	}
	if len(arr.writes()) != n {
		t.Fatal("tried again within the hour")
	}
	old := deleteRetryAfter
	deleteRetryAfter = 0
	defer func() { deleteRetryAfter = old }()
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err != nil {
		t.Fatalf("an hourly retry that fails again must not alert: %v", err)
	}
	if len(arr.writes()) == n {
		t.Fatal("not tried again after the hour")
	}
}

// fakePlexItems answers /library/metadata/<keys> from a fixed set of items.
func fakePlexItems(items map[string]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var parts []string
		for _, k := range strings.Split(strings.TrimPrefix(r.URL.Path, "/library/metadata/"), ",") {
			if v, ok := items[k]; ok {
				parts = append(parts, v)
			}
		}
		if len(parts) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"MediaContainer":{"Metadata":[` + strings.Join(parts, ",") + `]}}`))
	})
}

// Watching either copy of an episode, the DVR recording or Sonarr's file,
// counts as watching both.
func TestWatchingEitherCopyCountsForBoth(t *testing.T) {
	arr := &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Season 1/Andor - S01E01.mkv"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	items := map[string]string{
		"r1": `{"ratingKey":"r1","type":"episode","guid":"plex://episode/e1","viewCount":0}`, // the recording: not played
		"k1": `{"ratingKey":"k1","type":"episode","guid":"plex://episode/e1","viewCount":1}`, // Sonarr's copy: watched
	}
	px := httptest.NewServer(fakePlexItems(items))
	defer px.Close()
	e.plex = plex.NewClient(px.URL, "x")
	ctx := context.Background()
	st.DB.Exec(`UPDATE arr_items SET path='/tv/Andor' WHERE instance='sonarr' AND arr_id=5`)
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,file,guid,seen_at) VALUES
		('srv','r1','9','DVR','episode','x','Andor (2022)',1,1,'/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts','plex://episode/e1',1),
		('srv','k1','2','TV','episode','x','Andor',1,1,'/tv/Andor/Season 1/Andor - S01E01.mkv','plex://episode/e1',1)`)
	if !e.watchedOtherCopy(ctx, e.plex, "plex://episode/e1", "r1") {
		t.Fatal("Sonarr's copy was watched")
	}
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}})
	if got, _ := e.replacedRecordings(ctx); len(got) != 1 || got[0].PlexKey != "r1" {
		t.Fatalf("the recording goes once Sonarr's copy is watched: %+v", got)
	}
	// Neither copy watched: the recording stays.
	items["k1"] = `{"ratingKey":"k1","type":"episode","guid":"plex://episode/e1","viewCount":0}`
	if e.watchedOtherCopy(ctx, e.plex, "plex://episode/e1", "r1") {
		t.Fatal("nothing was watched")
	}
	if got, _ := e.replacedRecordings(ctx); len(got) != 0 {
		t.Fatalf("an unwatched recording never goes: %+v", got)
	}
}

// The DVR rule looks up a show's other copies once, for all its episodes.
func TestOtherCopiesWatchedPerShow(t *testing.T) {
	e, st := deleteEngine(t, "http://127.0.0.1:1")
	items := map[string]string{
		"k1": `{"ratingKey":"k1","type":"episode","guid":"plex://episode/e1","viewCount":1}`,
		"k2": `{"ratingKey":"k2","type":"episode","guid":"plex://episode/e2","viewCount":0}`,
	}
	px := httptest.NewServer(fakePlexItems(items))
	defer px.Close()
	c := plex.NewClient(px.URL, "x")
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,type,title,guid,seen_at) VALUES
		('srv','r1','9','episode','x','plex://episode/e1',1),('srv','r2','9','episode','x','plex://episode/e2',1),
		('srv','k1','2','episode','x','plex://episode/e1',1),('srv','k2','2','episode','x','plex://episode/e2',1)`)
	leaves := []*plex.LibItem{{RatingKey: "r1", GUID: "plex://episode/e1"}, {RatingKey: "r2", GUID: "plex://episode/e2"}}
	got := e.otherCopiesWatched(context.Background(), leaves, []string{"Sam"}, map[string]*plex.Client{"sam": c})
	if !got["Sam"]["plex://episode/e1"] || got["Sam"]["plex://episode/e2"] {
		t.Fatalf("other copies: %v", got)
	}
}

// Sonarr's file list for a series is remembered between checks.
func TestSonarrFilesRemembered(t *testing.T) {
	arr := &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Season 1/Andor - S01E01.mkv"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, _ := deleteEngine(t, srv.URL)
	ctx := context.Background()
	s := store.ArrItem{Instance: "sonarr", ArrID: 5, Title: "Andor"}
	asks := func() int {
		arr.mu.Lock()
		defer arr.mu.Unlock()
		return arr.gets
	}
	if _, err := e.sonarrFilesRemembered(ctx, s); err != nil {
		t.Fatal(err)
	}
	n := asks()
	if _, err := e.sonarrFilesRemembered(ctx, s); err != nil || asks() != n {
		t.Fatalf("asked Sonarr again within the window: %d -> %d", n, asks())
	}
}

// A watched recording that Plex keeps in one entry with another file (here
// Sonarr's) is never deleted: deleting the entry would delete both files.
func TestSharedEntryRecordingNeverDeleted(t *testing.T) {
	arr := &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Season 1/Andor - S01E01.mkv"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	shared := `{"ratingKey":"s1","type":"episode","grandparentTitle":"Andor (2022)","parentIndex":1,"index":1,"viewCount":1,"librarySectionTitle":"DVR",
		"Media":[{"Part":[{"file":"/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts"}]},{"Part":[{"file":"/tv/Andor/Season 1/Andor - S01E01.mkv"}]}]}`
	var deletes int
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes++
			return
		}
		fakePlexItems(map[string]string{"s1": shared}).ServeHTTP(w, r)
	}))
	defer px.Close()
	e.plex = plex.NewClient(px.URL, "x")
	ctx := context.Background()
	st.DB.Exec(`UPDATE arr_items SET path='/tv/Andor' WHERE instance='sonarr' AND arr_id=5`)
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,file,seen_at)
		VALUES('srv','s1','9','DVR','episode','x','Andor (2022)',1,1,'/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts',1)`)
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}})
	if got, _ := e.replacedRecordings(ctx); len(got) != 0 {
		t.Fatalf("a shared entry was listed to go: %+v", got)
	}
	err := e.deleteRecording(ctx, DeleteCandidate{FromPlex: true, PlexKey: "s1", Title: "Andor (2022)", Item: "S01E01",
		Path: "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts"})
	if err == nil || !strings.Contains(err.Error(), "delete both") || deletes != 0 {
		t.Fatalf("err %v, deletes %d", err, deletes)
	}
}
