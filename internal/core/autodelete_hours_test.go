package core

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Waits saved in days, before they were in hours, keep their length.
func TestWaitsSavedInDaysKeepTheirLength(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	st.SetKV(ctx, dvrRulesKey, `{"libraries":["DVR"],"users":["sam"],"grace_days":2}`)
	if got := e.DVRRules(ctx).GraceMinutes; got != 48*60 {
		t.Fatalf("DVR wait of 2 days: %d minutes", got)
	}
	st.SetKV(ctx, dvrRulesKey, `{"libraries":["DVR"],"users":["sam"],"grace_days":0}`)
	if got := e.DVRRules(ctx).GraceMinutes; got != 0 {
		t.Fatalf("DVR wait of 0 days: %d hours", got)
	}
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, GraceMinutes: 180})
	if got := e.DVRRules(ctx).GraceMinutes; got != 180 {
		t.Fatalf("saved in minutes: %d", got)
	}
	st.SetKV(ctx, dvrRulesKey, `{"libraries":["DVR"],"grace_hours":2}`)
	if got := e.DVRRules(ctx).GraceMinutes; got != 120 {
		t.Fatalf("DVR wait saved as 2 hours: %d minutes", got)
	}
	st.SetKV(ctx, deleteOptionsKey, `{"delay_hours":1,"tag":"autodelete","wait_days":0}`)
	if got := e.AutoDeleteOptions(ctx).NewWaitMinutes(); got != 0 {
		t.Fatalf("new-title wait of 0 days: %d hours", got)
	}
}

// A title's own wait is counted in hours from the last watch.
func TestTitleWaitIsInHours(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetAutoDelete(ctx, true)
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "Alex", time.Now().Add(-2*time.Hour), "test", "", false)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex"}, true, 180)
	e.RunAutoDeleteOnce(ctx, func(string) {})
	if got := arr.writes(); len(got) != 0 {
		t.Fatalf("watched 2 hours ago with a 3-hour wait: %v", got)
	}
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex"}, true, 60)
	e.RunAutoDeleteOnce(ctx, func(string) {})
	if got := arr.writes(); len(got) != 2 {
		t.Fatalf("watched 2 hours ago with a 1-hour wait: %v", got)
	}
}
