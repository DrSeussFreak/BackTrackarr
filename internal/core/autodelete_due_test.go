package core

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// A file whose wait ends is deleted then, by its own check, without anyone
// pressing Run and without the hourly check.
func TestAutoDeleteComesBackWhenTheWaitEnds(t *testing.T) {
	old := deleteDueSlack
	deleteDueSlack = 20 * time.Millisecond
	t.Cleanup(func() { deleteDueSlack = old })
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetAutoDelete(ctx, true)
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "Alex", time.Now().Add(-2*time.Hour), "test", "", false)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex"}, true, 0)
	// One hour on the waiting list.
	e.SetAutoDeleteOptions(ctx, DeleteOptions{DelayHours: 1, Tag: defaultDeleteTag})
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := arr.writes(); len(got) != 0 {
		t.Fatalf("inside the hour: %v", got)
	}
	e.soon.mu.Lock()
	armed := e.soon.due != nil
	e.soon.mu.Unlock()
	if !armed {
		t.Fatal("a check should be set for when the hour ends")
	}
	// Move the file's turn to a moment from now, as if the hour had passed.
	if _, err := st.DB.Exec(`UPDATE autodelete_pending SET due_at=?`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	e.autoDeleteWhenDue(time.Now().Unix())
	deadline := time.Now().Add(5 * time.Second)
	for len(arr.writes()) < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := arr.writes(); len(got) != 2 || got[1] != "DELETE /api/v3/moviefile/70" {
		t.Fatalf("when the wait ended: %v", got)
	}
	time.Sleep(100 * time.Millisecond)
	e.soon.mu.Lock()
	armed = e.soon.due != nil
	e.soon.mu.Unlock()
	if armed {
		t.Fatal("nothing is waiting, so no further check should be set")
	}
}
