package core

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Delete now removes a watched file at once: no wait, and no master switch.
// Everything else still has to hold.
func TestDeleteNowSkipsOnlyTheWait(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetAutoDeleteOptions(ctx, DeleteOptions{DelayHours: 24, Tag: defaultDeleteTag}) // a day on the waiting list
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	st.UpsertMedia(ctx, &m)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex", "Sam"}, true, 0)
	st.RecordPlay(ctx, m.ID, "Alex", time.Now().Add(-3*time.Hour), "test", "", false)
	said := ""
	run := func(keys ...string) error {
		return e.DeleteNow(ctx, keys, func(s string) { said = s })
	}
	key := func() string {
		t.Helper()
		prev, err := e.PreviewDeletes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(prev.Ready) != 1 {
			t.Fatalf("ready: %+v", prev.Ready)
		}
		return prev.Ready[0].Key
	}

	// Sam hasn't watched it: not ready, so even a made-up key deletes nothing.
	if err := run("arr|radarr|70"); err != nil || len(arr.writes()) != 0 || !strings.Contains(said, "1 no longer ready") {
		t.Fatalf("not watched by everyone: %v %q %v", err, said, arr.writes())
	}
	st.RecordPlay(ctx, m.ID, "Sam", time.Now().Add(-2*time.Hour), "test", "", false)
	k := key()

	// The hourly run only puts it on the waiting list.
	e.SetAutoDelete(ctx, true)
	e.RunAutoDeleteOnce(ctx, func(string) {})
	e.SetAutoDelete(ctx, false)
	if len(arr.writes()) != 0 {
		t.Fatalf("the wait should hold it: %v", arr.writes())
	}
	// Someone starts watching: Delete now leaves it alone.
	st.PutSession(ctx, store.Session{Key: "x", MediaID: m.ID, User: "Sam", State: model.ActStart})
	if err := run(k); err != nil || len(arr.writes()) != 0 {
		t.Fatalf("being watched: %v %v", err, arr.writes())
	}
	st.DeleteSession(ctx, "x")
	// Kept by hand: Delete now leaves it alone.
	e.KeepFile(ctx, k, "radarr", "Heat", "Heat")
	if err := run(k); err != nil || len(arr.writes()) != 0 {
		t.Fatalf("kept: %v %v", err, arr.writes())
	}
	e.AllowFile(ctx, k)
	// A different key than the ready one: nothing.
	if err := run("arr|radarr|999"); err != nil || len(arr.writes()) != 0 {
		t.Fatalf("another file's key: %v %v", err, arr.writes())
	}
	// Now for real, with the master switch off and 24 hours still to wait.
	if err := run(k); err != nil {
		t.Fatal(err)
	}
	if got := arr.writes(); len(got) != 2 || got[0] != "PUT /api/v3/movie/editor" || got[1] != "DELETE /api/v3/moviefile/70" || said != "deleted 1" {
		t.Fatalf("delete now: %v %q", got, said)
	}
	log, _ := st.DeleteLog(ctx, 5)
	if len(log) != 1 || log[0].Status != "deleted now" || log[0].Users != "Alex, Sam" {
		t.Fatalf("log: %+v", log)
	}
	if p, _ := st.PendingDeletes(ctx); len(p) != 0 {
		t.Fatalf("it should be off the waiting list: %+v", p)
	}
}
