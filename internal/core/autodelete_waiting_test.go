package core

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// A file everyone has watched that is still inside its title's wait shows
// under Waiting, not Ready. The scheduled run leaves it; Delete now can take
// it early.
func TestWaitingFilesShowAndCanGoEarly(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetAutoDelete(ctx, true)
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	st.UpsertMedia(ctx, &m)
	watched := time.Now().Add(-20 * time.Minute)
	st.RecordPlay(ctx, m.ID, "Alex", watched, "test", "", false)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex"}, true, 60) // a 1 hour wait

	prev, err := e.PreviewDeletes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Ready) != 0 || len(prev.Waiting) != 1 {
		t.Fatalf("ready %d, waiting %d", len(prev.Ready), len(prev.Waiting))
	}
	w := prev.Waiting[0]
	if want := watched.Unix() + 3600; w.DueAt != want || w.Kind != "movie" {
		t.Fatalf("waiting: %+v (due want %d)", w, want)
	}

	e.RunAutoDeleteOnce(ctx, func(string) {})
	if len(arr.writes()) != 0 {
		t.Fatalf("the scheduled run must wait: %v", arr.writes())
	}

	// Kept: it leaves the waiting list.
	e.KeepFile(ctx, w.Key, "radarr", "Heat", "Heat")
	if prev, _ := e.PreviewDeletes(ctx); len(prev.Waiting) != 0 {
		t.Fatalf("a kept file still shows as waiting")
	}
	if err := e.DeleteNow(ctx, []string{w.Key}, func(string) {}); err != nil || len(arr.writes()) != 0 {
		t.Fatalf("kept file deleted: %v %v", err, arr.writes())
	}
	e.AllowFile(ctx, w.Key)

	said := ""
	if err := e.DeleteNow(ctx, []string{w.Key}, func(s string) { said = s }); err != nil {
		t.Fatal(err)
	}
	if got := arr.writes(); len(got) != 2 || got[1] != "DELETE /api/v3/moviefile/70" || said != "deleted 1" {
		t.Fatalf("delete early: %v %q", got, said)
	}
}

// With no wait (0 hours), a watched file is ready at once and never waits.
func TestNoWaitMeansReadyNotWaiting(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "Alex", time.Now().Add(-time.Minute), "test", "", false)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex"}, true, 0)
	prev, err := e.PreviewDeletes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Ready) != 1 || len(prev.Waiting) != 0 {
		t.Fatalf("ready %d, waiting %d", len(prev.Ready), len(prev.Waiting))
	}
}
