package core

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func nowPlaying(t *testing.T, st *store.Store, m model.Media) {
	t.Helper()
	ctx := context.Background()
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSession(ctx, store.Session{Key: fmt.Sprintf("Alex|%d|TV", m.ID), MediaID: m.ID, User: "Alex", State: model.ActStart}); err != nil {
		t.Fatal(err)
	}
}

func itemsOf(cs []DeleteCandidate) string {
	out := map[string]bool{}
	for _, c := range cs {
		out[c.Item] = true
	}
	return fmt.Sprint(out)
}

// Watching the next episode doesn't hold back the one before it.
func TestOnlyTheEpisodePlayingIsHeldBack(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	for ep := 1; ep <= 4; ep++ {
		watch(t, st, "Alex", ep, time.Hour)
	}
	if err := st.SaveDeleteRule(ctx, "sonarr", 5, []string{"Alex"}, true, 5); err != nil {
		t.Fatal(err)
	}
	ep := func(n int) model.Media {
		return model.Media{Kind: model.Episode, Title: fmt.Sprintf("Ep %d", n), ShowTitle: "Andor", Season: 1, Episode: n, ShowIDs: model.IDs{TVDB: 393189}}
	}
	check := func(why, want string, held int) {
		t.Helper()
		prev, err := e.PreviewDeletes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := itemsOf(prev.Ready); got != want || len(prev.Skipped) != held {
			t.Fatalf("%s: ready %s, want %s; skipped %+v", why, got, want, prev.Skipped)
		}
	}
	check("nothing playing", "map[S01E01:true S01E02:true S01E03+S01E04:true]", 0)
	nowPlaying(t, st, ep(2))
	check("episode 2 playing", "map[S01E01:true S01E03+S01E04:true]", 1)
	nowPlaying(t, st, ep(4)) // half of a double episode's file
	check("episode 4 playing too", "map[S01E01:true]", 2)
	// An episode whose number isn't known could be any of them.
	nowPlaying(t, st, model.Media{Kind: model.Episode, Title: "?", ShowTitle: "Andor", ShowIDs: model.IDs{TVDB: 393189}, PlexGUID: "plex://episode/unknown"})
	if _, err := st.DB.Exec(`UPDATE media SET season=NULL, episode=NULL WHERE plex_guid='plex://episode/unknown'`); err != nil {
		t.Fatal(err)
	}
	check("an unnumbered episode playing", "map[]", 3)
}

// The same for DVR recordings.
func TestOnlyTheRecordingPlayingIsHeldBack(t *testing.T) {
	ctx := context.Background()
	f := newFakePlex("srvA")
	f.add(map[string]any{"ratingKey": "20", "type": "show", "title": "Ghosts", "librarySectionTitle": "DVR"})
	e, st, _ := testEngine(t, f, &config.Config{})
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,data,seen_at) VALUES('srvA','20','DVR','show','Ghosts',?,1)`, packForTest(t, `{}`))
	var second model.Media
	for i := 1; i <= 2; i++ {
		guid := fmt.Sprintf("plex://episode/g%d", i)
		f.add(map[string]any{"ratingKey": fmt.Sprint(20 + i), "type": "episode", "title": "x", "index": i, "parentIndex": 6, "guid": guid,
			"grandparentTitle": "Ghosts", "grandparentRatingKey": "20", "viewCount": 1, "librarySectionTitle": "DVR",
			"Media": []any{map[string]any{"Part": []any{map[string]any{"file": fmt.Sprintf("/dvr/Ghosts/S06E0%d.ts", i)}}}}})
		// Known here under Sonarr's name for the show: the guid still matches.
		second = model.Media{Kind: model.Episode, ShowTitle: "Ghosts (US)", Season: 6, Episode: i, Title: "x", PlexGUID: guid}
		if err := st.UpsertMedia(ctx, &second); err != nil {
			t.Fatal(err)
		}
		st.RecordPlay(ctx, second.ID, "alice", time.Now().Add(-time.Hour), "plex-webhook", "", false)
	}
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, Users: []string{"alice"}, Shows: []string{"20"}, GraceMinutes: 5})
	if got, _, _ := e.dvrCandidates(ctx); itemsOf(got) != "map[S06E01:true S06E02:true]" {
		t.Fatalf("nothing playing: %+v", got)
	}
	nowPlaying(t, st, second)
	got, skipped, problems := e.dvrCandidates(ctx)
	if itemsOf(got) != "map[S06E01:true]" || len(skipped) != 1 || skipped[0].Item != "S06E02" || len(problems) != 0 {
		t.Fatalf("episode 2 playing: %+v %+v %v", got, skipped, problems)
	}
}

// A watched recording Sonarr has a copy of isn't deleted while it is rewatched.
func TestReplacedRecordingWaitsWhilePlaying(t *testing.T) {
	arr := &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Season 1/Andor - S01E01.mkv"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	px := httptest.NewServer(fakePlexItems(map[string]string{"r1": `{"ratingKey":"r1","type":"episode","guid":"plex://episode/e1","viewCount":1}`}))
	defer px.Close()
	e.plex = plex.NewClient(px.URL, "x")
	ctx := context.Background()
	st.DB.Exec(`UPDATE arr_items SET path='/tv/Andor' WHERE instance='sonarr' AND arr_id=5`)
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,file,guid,seen_at) VALUES
		('srv','r1','9','DVR','episode','x','Andor',1,1,'/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts','plex://episode/e1',1)`)
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}})
	if got, _ := e.replacedRecordings(ctx); len(got) != 1 {
		t.Fatalf("watched and not playing: %+v", got)
	}
	nowPlaying(t, st, model.Media{Kind: model.Episode, Title: "x", ShowTitle: "Andor", Season: 1, Episode: 1, PlexGUID: "plex://episode/e1"})
	if got, _ := e.replacedRecordings(ctx); len(got) != 0 {
		t.Fatalf("deleted while playing: %+v", got)
	}
}
