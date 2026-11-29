package core

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// markFixture is a show with three episodes in Plex (one already watched
// there, one not out yet) and nothing recorded here.
func markFixture(t *testing.T) (*Engine, *fakePlex) {
	t.Helper()
	f := newFakePlex("srvA")
	future := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	f.add(map[string]any{"ratingKey": "20", "type": "show", "title": "Severance", "librarySectionID": 2, "librarySectionTitle": "TV"})
	for i, ep := range []struct {
		air   string
		views int
	}{{"2022-02-18", 0}, {"2022-02-25", 1}, {"2022-03-04", 0}, {future, 0}} {
		f.add(map[string]any{"ratingKey": fmt.Sprint(21 + i), "type": "episode", "title": fmt.Sprintf("Episode %d", i+1), "index": i + 1, "parentIndex": 1,
			"grandparentTitle": "Severance", "grandparentRatingKey": "20", "originallyAvailableAt": ep.air, "viewCount": ep.views,
			"librarySectionID": 2, "librarySectionTitle": "TV", "Guid": []any{map[string]any{"id": fmt.Sprintf("tvdb://%d", 9000+i)}}})
	}
	eng, st, _ := testEngine(t, f, &config.Config{})
	for _, k := range []string{"20", "21", "22", "23", "24"} {
		it := f.items[k]
		data := fmt.Sprintf(`{"originallyAvailableAt":%q}`, it["originallyAvailableAt"])
		if it["type"] == "show" {
			data = `{}`
		}
		_, err := st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,grandparent_title,idx,parent_idx,data,seen_at)
			VALUES('srvA',?,?,?,?,?,?,?,?,1)`, k, "TV", it["type"], it["title"], it["grandparentTitle"], it["index"], it["parentIndex"], packForTest(t, data))
		if err != nil {
			t.Fatal(err)
		}
	}
	return eng, f
}

func TestMarkShowWatched(t *testing.T) {
	ctx := context.Background()
	eng, f := markFixture(t)
	req := MarkRequest{Kind: "show", Show: "Severance", User: "alice", When: "release"}

	// The preview changes nothing.
	plan, err := eng.PlanMark(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Here != 3 || plan.Unaired != 1 || plan.Already != 0 || plan.Plex != 2 || plan.NoDate != 0 {
		t.Fatalf("plan: %+v", plan)
	}
	if n := playTotal(t, eng); n != 0 || len(f.marked) != 0 {
		t.Fatalf("a preview recorded %d plays and marked %v", n, f.marked)
	}

	msg, err := eng.Mark(ctx, req, true, noReport)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "3 recorded") || !strings.Contains(msg, "2 marked in Plex") {
		t.Fatalf("summary: %s", msg)
	}
	// Plex: only the two it showed unwatched, on the owner's account. Episode 2 is untouched.
	if got := strings.Join(f.marked, ","); got != "21 ownertok,23 ownertok" {
		t.Fatalf("marked in Plex: %s", got)
	}
	// Each play is dated the evening the episode came out.
	eps, _ := eng.ShowEpisodes(ctx, "Severance", "alice")
	if len(eps) != 4 || !eps[0].Watched() || !eps[1].Watched() || !eps[2].Watched() || eps[3].Watched() {
		t.Fatalf("episodes: %+v", eps)
	}
	if got := time.Unix(eps[0].Last, 0).In(time.Local).Format("2006-01-02 15"); got != "2022-02-18 20" {
		t.Fatalf("first episode watched at %s", got)
	}

	// The library scan sees Plex's new views and must not count them again.
	if err := eng.st.SetKV(ctx, "watchscan|alice|1", "1"); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"21", "23"} {
		if !eng.markedByThisApp(ctx, k, time.Now().Unix()) {
			t.Fatalf("%s should be known as marked here", k)
		}
	}
	if eng.markedByThisApp(ctx, "22", time.Now().Unix()) || eng.markedByThisApp(ctx, "21", time.Now().Add(time.Hour).Unix()) {
		t.Fatal("only this app's own marks, close in time, are skipped")
	}

	// Doing it again does nothing anywhere.
	plan, _ = eng.PlanMark(ctx, req)
	if plan.Here != 0 || plan.Already != 3 || plan.Plex != 0 {
		t.Fatalf("second plan: %+v", plan)
	}
	if _, err := eng.Mark(ctx, req, true, noReport); err != nil {
		t.Fatal(err)
	}
	if n := playTotal(t, eng); n != 3 || len(f.marked) != 2 {
		t.Fatalf("a repeat recorded more: %d plays, %v", n, f.marked)
	}
}

func TestMarkNeverTouchesOtherPeoplesPlex(t *testing.T) {
	ctx := context.Background()
	eng, f := markFixture(t)
	req := MarkRequest{Kind: "season", Show: "Severance", Season: 1, User: "bob", When: "now"}
	plan, err := eng.PlanMark(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Here != 3 || plan.Plex != 0 || !strings.Contains(plan.PlexNote, "only the server owner") {
		t.Fatalf("plan for another person: %+v", plan)
	}
	if _, err := eng.Mark(ctx, req, true, noReport); err != nil {
		t.Fatal(err)
	}
	if len(f.marked) != 0 {
		t.Fatalf("Plex was changed for someone else: %v", f.marked)
	}
	if n := playTotal(t, eng); n != 3 {
		t.Fatalf("plays: %d", n)
	}

	// The owner, with the Plex box unticked: recorded here, Plex left alone.
	own := MarkRequest{Kind: "season", Show: "Severance", Season: 1, Episode: 1, User: "alice", When: "now"}
	if _, err := eng.Mark(ctx, own, false, noReport); err != nil {
		t.Fatal(err)
	}
	if len(f.marked) != 0 || playTotal(t, eng) != 4 {
		t.Fatalf("unticked: marked %v, plays %d", f.marked, playTotal(t, eng))
	}
	// Recorded here but Plex still disagrees: ticking the box later brings Plex into line, with no second play.
	plan, _ = eng.PlanMark(ctx, own)
	if plan.Here != 0 || plan.Already != 1 || plan.Plex != 1 {
		t.Fatalf("contrary state: %+v", plan)
	}
	if _, err := eng.Mark(ctx, own, true, noReport); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.marked, ",") != "21 ownertok" || playTotal(t, eng) != 4 {
		t.Fatalf("after fixing Plex: %v, plays %d", f.marked, playTotal(t, eng))
	}
}

func TestMarkMovieAtAChosenTime(t *testing.T) {
	ctx := context.Background()
	eng, f := markFixture(t)
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	if err := eng.st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	eng.st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,year,data,seen_at) VALUES('srvA','10','Movies','movie','Heat',1995,?,1)`, packForTest(t, `{}`))
	if _, err := eng.PlanMark(ctx, MarkRequest{Kind: "movie", MediaID: m.ID, User: "alice", When: "at", At: time.Now().Add(time.Hour)}); err == nil {
		t.Fatal("a time in the future must be refused")
	}
	at := time.Date(2020, 5, 1, 21, 30, 0, 0, time.Local)
	req := MarkRequest{Kind: "movie", MediaID: m.ID, User: "alice", When: "at", At: at}
	plan, err := eng.PlanMark(ctx, req)
	if err != nil || plan.Here != 1 || plan.Plex != 1 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if _, err := eng.Mark(ctx, req, true, noReport); err != nil {
		t.Fatal(err)
	}
	plays, _ := eng.st.MediaPlays(ctx, m.ID, "alice")
	if len(plays) != 1 || plays[0].WatchedAt != at.Unix() || plays[0].Source != "manual" {
		t.Fatalf("plays: %+v", plays)
	}
	if strings.Join(f.marked, ",") != "10 ownertok" {
		t.Fatalf("marked: %v", f.marked)
	}
	// A manual mark is not something playing right now.
	var sessions int
	eng.st.DB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions)
	if sessions != 0 {
		t.Fatalf("marking watched left %d sessions in Now playing", sessions)
	}
}

func playTotal(t *testing.T, e *Engine) int {
	t.Helper()
	var n int
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM plays`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func packForTest(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	w.Write([]byte(s))
	w.Close()
	return b.Bytes()
}
