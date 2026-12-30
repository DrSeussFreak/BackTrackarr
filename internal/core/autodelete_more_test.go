package core

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func deleteLog(t *testing.T, st *store.Store) string {
	t.Helper()
	rows, err := st.DeleteLog(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, r.Title+" "+r.Item+": "+r.Status)
	}
	return strings.Join(out, " | ")
}

func TestAutoDeleteWaitsAndCanBeKept(t *testing.T) {
	arr := &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/S01E01.mkv"},{"id":20,"path":"/tv/Andor/S01E02.mkv"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	nop := func(string) {}
	e.SetAutoDeleteOptions(ctx, DeleteOptions{DelayHours: 24, Tag: defaultDeleteTag})
	e.SetAutoDelete(ctx, true)
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"Alex"}, true, 1440)
	watch(t, st, "Alex", 1, 72*time.Hour)
	watch(t, st, "Alex", 2, 72*time.Hour)

	// First run: both are scheduled, nothing is deleted.
	if err := e.RunAutoDeleteOnce(ctx, nop); err != nil {
		t.Fatal(err)
	}
	if len(arr.writes()) != 0 {
		t.Fatalf("deleted before the wait was over: %v", arr.writes())
	}
	prev, _ := e.PreviewDeletes(ctx)
	if len(prev.Ready) != 2 || !prev.Ready[0].Scheduled || prev.Ready[0].DueAt < time.Now().Add(23*time.Hour).Unix() {
		t.Fatalf("both should be waiting about a day: %+v", prev.Ready)
	}
	// The owner keeps episode 1.
	var keep DeleteCandidate
	for _, c := range prev.Ready {
		if c.Item == "S01E01" {
			keep = c
		}
	}
	if err := e.KeepFile(ctx, keep.Key, keep.Instance, keep.Title, keep.Item); err != nil {
		t.Fatal(err)
	}
	// The wait ends.
	st.DB.Exec(`UPDATE autodelete_pending SET due_at=1 WHERE state='pending'`)
	if err := e.RunAutoDeleteOnce(ctx, nop); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(arr.writes(), ","); got != "PUT /api/v3/episode/monitor,DELETE /api/v3/episodefile/20" {
		t.Fatalf("only episode 2 should go: %s", got)
	}
	prev, _ = e.PreviewDeletes(ctx)
	if len(prev.Kept) != 1 || prev.Kept[0].Item != "S01E01" {
		t.Fatalf("kept: %+v", prev.Kept)
	}
	for _, c := range prev.Ready {
		if c.Item == "S01E01" {
			t.Fatal("a kept file is still listed as ready")
		}
	}
	// Allowed again: it starts its wait from the beginning.
	e.AllowFile(ctx, keep.Key)
	e.RunAutoDeleteOnce(ctx, nop)
	if strings.Contains(strings.Join(arr.writes(), ","), "episodefile/10") {
		t.Fatal("an allowed file must wait again, not be deleted at once")
	}
	// Its file is replaced while it waits (an upgrade): the wait starts over, and the log says why.
	arr.mu.Lock()
	arr.files = `[{"id":10,"path":"/tv/Andor/S01E01.2160p.mkv"}]`
	arr.mu.Unlock()
	st.DB.Exec(`UPDATE autodelete_pending SET due_at=1 WHERE state='pending'`)
	e.RunAutoDeleteOnce(ctx, nop)
	// (The stand-in Sonarr never forgets episode 2, so only episode 1 is checked here.)
	if strings.Contains(strings.Join(arr.writes(), ","), "episodefile/10") || !strings.Contains(deleteLog(t, st), "Andor S01E01: skipped: the file changed") {
		t.Fatalf("a changed file was deleted, or not logged: %v | %s", arr.writes(), deleteLog(t, st))
	}
	// The rule is switched off while something waits: it leaves the list.
	e.RunAutoDeleteOnce(ctx, nop) // scheduled again with the new file
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"Alex"}, false, 1440)
	e.RunAutoDeleteOnce(ctx, nop)
	if p, _ := st.PendingDeletes(ctx); len(p) != 0 {
		t.Fatalf("nothing should be waiting once the rule is off: %+v", p)
	}
}

func TestAutoDeleteByTag(t *testing.T) {
	arr := &fakeArr{tags: `[{"id":3,"label":"AutoDelete"},{"id":4,"label":"other"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	// Heat carries the tag in Radarr; Andor carries a different one.
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 949, Data: []byte(`{"tags":[3]}`)})
	st.SaveArrItem(ctx, store.ArrItem{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Andor", TVDB: 393189, Data: []byte(`{"tags":[4]}`)})
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "Alex", time.Now().Add(-72*time.Hour), "test", "", false)
	watch(t, st, "Alex", 1, 72*time.Hour)
	e.SetAutoDeleteOptions(ctx, DeleteOptions{DelayHours: 0, Tag: "autodelete", TagUsers: []string{"Alex"}})

	ready, problems, err := e.PreviewAutoDelete(ctx)
	if err != nil || len(problems) != 0 {
		t.Fatal(err, problems)
	}
	if len(ready) != 1 || ready[0].Title != "Heat" || !ready[0].Tagged {
		t.Fatalf("only the tagged movie should be ready: %+v", ready)
	}
	// Someone else must watch too: not ready until they have.
	e.SetAutoDeleteOptions(ctx, DeleteOptions{Tag: "autodelete", TagUsers: []string{"Alex", "Sam"}})
	if ready, _, _ := e.PreviewAutoDelete(ctx); len(ready) != 0 {
		t.Fatalf("Sam hasn't watched: %+v", ready)
	}
	// No tag name: tags are off.
	e.SetAutoDeleteOptions(ctx, DeleteOptions{Tag: "", TagUsers: []string{"Alex"}})
	if ready, _, _ := e.PreviewAutoDelete(ctx); len(ready) != 0 {
		t.Fatalf("tags are off: %+v", ready)
	}
	// The tag still needs the master switch.
	e.SetAutoDeleteOptions(ctx, DeleteOptions{Tag: "autodelete", TagUsers: []string{"Alex"}})
	e.RunAutoDeleteOnce(ctx, func(string) {})
	if len(arr.writes()) != 0 {
		t.Fatalf("deleted with the master switch off: %v", arr.writes())
	}
}

func TestAutoDeleteAsksPlexToo(t *testing.T) {
	ctx := context.Background()
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	f := newFakePlex("srvA") // Heat is ratingKey 10, guid plex://movie/heat
	cfg := &config.Config{Arr: []config.ArrInstance{{Kind: "radarr", Name: "radarr", URL: srv.URL, APIKey: "k"}}}
	e, st, _ := testEngine(t, f, cfg)
	e.SetAutoDeleteOptions(ctx, DeleteOptions{DelayHours: 0})
	st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: 7, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 949, Data: []byte(`{}`)})
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,year,guid,data,seen_at) VALUES('srvA','10','Movies','movie','Heat',1995,'plex://movie/heat',?,1)`, packForTest(t, `{}`))
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}, PlexGUID: "plex://movie/heat"}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "alice", time.Now().Add(-72*time.Hour), "trakt-import", "", false)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"alice"}, true, 1440)

	// Recorded as watched here, but Plex says it isn't: held back, with the reason.
	prev, err := e.PreviewDeletes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Ready) != 0 || len(prev.Skipped) != 1 || !strings.Contains(prev.Skipped[0].Why, "Plex doesn't show it as watched by alice") {
		t.Fatalf("Plex disagrees: %+v", prev)
	}
	// Plex agrees: ready.
	f.mu.Lock()
	f.items["10"]["viewCount"] = 1
	f.mu.Unlock()
	if prev, _ = e.PreviewDeletes(ctx); len(prev.Ready) != 1 || len(prev.Skipped) != 0 {
		t.Fatalf("Plex agrees: %+v", prev)
	}
	// A rule under the server's name for someone finds their plex.tv account.
	e.users, e.usersAt = []PlexUser{{Name: "alice1987", ServerName: "alice", Client: e.plex}}, time.Now()
	if prev, _ = e.PreviewDeletes(ctx); len(prev.Ready) != 1 || len(prev.Skipped) != 0 {
		t.Fatalf("by the server's name: %+v", prev)
	}
	e.users = nil
	// Someone who isn't a Plex user can't be confirmed.
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"carol"}, true, 1440)
	st.RecordPlay(ctx, m.ID, "carol", time.Now().Add(-72*time.Hour), "trakt-import", "", false)
	if prev, _ = e.PreviewDeletes(ctx); len(prev.Ready) != 0 || len(prev.Skipped) != 1 || !strings.Contains(prev.Skipped[0].Why, "carol isn't a Plex user") {
		t.Fatalf("not a Plex user: %+v", prev)
	}
	// A title only the copy lacks is looked up in Plex, and found.
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"alice"}, true, 1440)
	st.DB.Exec(`UPDATE plex_items SET deleted_at=1`)
	if prev, _ = e.PreviewDeletes(ctx); len(prev.Ready) != 1 || len(prev.Skipped) != 0 {
		t.Fatalf("Plex has it: %+v", prev)
	}
	// A title Plex doesn't list can't be double-checked either.
	f.mu.Lock()
	delete(f.items, "10")
	f.mu.Unlock()
	clear(e.live.looked)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"alice"}, true, 1440)
	st.DB.Exec(`UPDATE plex_items SET deleted_at=1`)
	if prev, _ = e.PreviewDeletes(ctx); len(prev.Ready) != 0 || len(prev.Skipped) != 1 || !strings.Contains(prev.Skipped[0].Why, "Plex doesn't list it") {
		t.Fatalf("not in Plex: %+v", prev)
	}
	if len(arr.writes()) != 0 || len(f.writes) != 0 {
		t.Fatal("a preview changed something")
	}
}

func TestDVRRecordingsAreDeletedFromPlex(t *testing.T) {
	ctx := context.Background()
	f := newFakePlex("srvA")
	f.add(map[string]any{"ratingKey": "20", "type": "show", "title": "Jeopardy!", "librarySectionTitle": "DVR"})
	for i, views := range []int{1, 0, 1} {
		k := fmt.Sprint(21 + i)
		f.add(map[string]any{"ratingKey": k, "type": "episode", "title": "Show " + k, "index": i + 1, "parentIndex": 40, "guid": "plex://episode/j" + k,
			"grandparentTitle": "Jeopardy!", "grandparentRatingKey": "20", "viewCount": views, "librarySectionTitle": "DVR",
			"Media": []any{map[string]any{"Part": []any{map[string]any{"file": "/dvr/Jeopardy/S40E0" + fmt.Sprint(i+1) + ".ts"}}}}})
	}
	e, st, _ := testEngine(t, f, &config.Config{})
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,data,seen_at) VALUES('srvA','20','DVR','show','Jeopardy!',?,1)`, packForTest(t, `{}`))
	// Episodes 1 and 2 were watched here; 3 wasn't (Plex alone isn't enough).
	for i := 1; i <= 2; i++ {
		m := model.Media{Kind: model.Episode, ShowTitle: "Jeopardy!", Season: 40, Episode: i, Title: "x", PlexGUID: fmt.Sprintf("plex://episode/j%d", 20+i), ShowIDs: model.IDs{TVDB: 77}}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		st.RecordPlay(ctx, m.ID, "alice", time.Now().Add(-72*time.Hour), "plex-webhook", "", false)
	}
	e.SetAutoDeleteOptions(ctx, DeleteOptions{DelayHours: 0})

	// No DVR library chosen: nothing, ever.
	if prev, _ := e.PreviewDeletes(ctx); len(prev.Ready) != 0 {
		t.Fatalf("no library is marked as DVR: %+v", prev.Ready)
	}
	// The library is chosen but not this show.
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, Users: []string{"alice"}, Shows: []string{"999"}, GraceMinutes: 1440})
	if prev, _ := e.PreviewDeletes(ctx); len(prev.Ready) != 0 {
		t.Fatalf("this show wasn't picked: %+v", prev.Ready)
	}
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, Users: []string{"alice"}, Shows: []string{"20"}, GraceMinutes: 1440})
	prev, err := e.PreviewDeletes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Ready) != 1 || prev.Ready[0].Item != "S40E01" || !prev.Ready[0].FromPlex || prev.Ready[0].Path != "/dvr/Jeopardy/S40E01.ts" {
		t.Fatalf("only the episode watched in both places: %+v", prev.Ready)
	}
	if len(prev.Skipped) != 1 || prev.Skipped[0].Item != "S40E02" {
		t.Fatalf("episode 2 is watched here but not in Plex: %+v", prev.Skipped)
	}
	c := prev.Ready[0]
	// The last look before deleting refuses anything that changed.
	for why, bad := range map[string]DeleteCandidate{
		"its file changed":              {PlexKey: "21", Title: "Jeopardy!", Item: "S40E01", Path: "/dvr/other.ts", FromPlex: true},
		"no longer the same episode":    {PlexKey: "21", Title: "Jeopardy!", Item: "S40E09", Path: c.Path, FromPlex: true},
		"no longer shows it as watched": {PlexKey: "22", Title: "Jeopardy!", Item: "S40E02", Path: "/dvr/Jeopardy/S40E02.ts", FromPlex: true},
		"something else under that id":  {PlexKey: "10", Title: "Jeopardy!", Item: "S40E01", Path: c.Path, FromPlex: true},
	} {
		if err := e.deleteRecording(ctx, bad); err == nil || !strings.Contains(err.Error(), why) {
			t.Fatalf("want %q, got %v", why, err)
		}
	}
	if len(f.writes) != 0 {
		t.Fatalf("a refused delete reached Plex: %v", f.writes)
	}
	// Off: nothing. On, but Plex has deletion disabled: explained, logged, file kept.
	e.RunAutoDeleteOnce(ctx, func(string) {})
	if len(f.writes) != 0 {
		t.Fatal("deleted with the master switch off")
	}
	e.SetAutoDelete(ctx, true)
	f.refuseDelete = true
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err == nil {
		t.Fatal("a refused delete should be reported")
	}
	if _, still := f.items["21"]; !still || !strings.Contains(deleteLog(t, st), "Jeopardy! S40E01: failed") {
		t.Fatalf("refused delete: %s", deleteLog(t, st))
	}
	if err := e.deleteRecording(ctx, c); err == nil || !strings.Contains(err.Error(), "Allow media deletion") {
		t.Fatalf("the refusal should say what to change in Plex: %v", err)
	}
	f.refuseDelete = false
	f.writes = nil
	e.ForgetDeleteFailures() // as Run now does once the cause is fixed
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if len(f.writes) != 1 || !strings.HasPrefix(f.writes[0], "DELETE /library/metadata/21?") || !strings.HasSuffix(f.writes[0], " ownertok") {
		t.Fatalf("writes: %v", f.writes)
	}
	if _, still := f.items["22"]; !still {
		t.Fatal("the unwatched episode was deleted")
	}
	if !strings.Contains(deleteLog(t, st), "Jeopardy! S40E01: deleted") {
		t.Fatalf("log: %s", deleteLog(t, st))
	}
	// Every recording gone: Plex drops the show, and a new recording comes
	// back under a new id. The old id is no error, and the chosen show is
	// still found by its name.
	delete(f.items, "20")
	delete(f.items, "22")
	delete(f.items, "23")
	f.add(map[string]any{"ratingKey": "30", "type": "show", "title": "Jeopardy!", "librarySectionTitle": "DVR"})
	f.add(map[string]any{"ratingKey": "31", "type": "episode", "title": "Show 31", "index": 4, "parentIndex": 40, "guid": "plex://episode/j31",
		"grandparentTitle": "Jeopardy!", "grandparentRatingKey": "30", "viewCount": 1, "librarySectionTitle": "DVR",
		"Media": []any{map[string]any{"Part": []any{map[string]any{"file": "/dvr/Jeopardy/S40E04.ts"}}}}})
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,data,seen_at) VALUES('srvA','30','DVR','show','Jeopardy!',?,1)`, packForTest(t, `{}`))
	store.ForgetPlexShows() // written straight to the table here, not through the archive
	m4 := model.Media{Kind: model.Episode, ShowTitle: "Jeopardy!", Season: 40, Episode: 4, Title: "x", PlexGUID: "plex://episode/j31", ShowIDs: model.IDs{TVDB: 77}}
	st.UpsertMedia(ctx, &m4)
	st.RecordPlay(ctx, m4.ID, "alice", time.Now().Add(-72*time.Hour), "plex-webhook", "", false)
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, Users: []string{"alice"}, Shows: []string{"20"}, GraceMinutes: 1440})
	prev, err = e.PreviewDeletes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Problems) != 0 {
		t.Fatalf("a show Plex no longer has is not a problem: %v", prev.Problems)
	}
	if len(prev.Ready) != 1 || prev.Ready[0].Item != "S40E04" || prev.Ready[0].PlexKey != "31" {
		t.Fatalf("the new recording under the show's new id: %+v", prev.Ready)
	}
	// A library that isn't marked as DVR is never touched, whatever else is set.
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"Movies"}, Users: []string{"alice"}, Whole: true})
	if err := e.deleteRecording(ctx, DeleteCandidate{PlexKey: "31", Title: "Jeopardy!", Item: "S40E04", Path: "/dvr/Jeopardy/S40E04.ts", FromPlex: true}); err == nil || !strings.Contains(err.Error(), "no longer in a DVR library") {
		t.Fatalf("outside the DVR libraries: %v", err)
	}
}
