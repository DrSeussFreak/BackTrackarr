package core

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// A wait of 0 means right after the watch, not at the next hourly check.
func TestAutoDeleteChecksRightAfterAWatch(t *testing.T) {
	old := deleteSoonAfter
	deleteSoonAfter = 30 * time.Millisecond
	t.Cleanup(func() { deleteSoonAfter = old })
	ctx := context.Background()
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	settle := func() { time.Sleep(400 * time.Millisecond) }
	setup := func(t *testing.T, on bool) (*Engine, *fakeArr, func(action string, at time.Time)) {
		arr := &fakeArr{tags: "[]"}
		srv := httptest.NewServer(arr)
		t.Cleanup(srv.Close)
		e, st := deleteEngine(t, srv.URL)
		st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex"}, true, 0)
		e.SetAutoDelete(ctx, on)
		return e, arr, func(action string, at time.Time) {
			t.Helper()
			if err := e.Ingest(ctx, model.Event{Action: action, Media: heat, User: "Alex", Player: "TV", Source: "plex", At: at}, false); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("the switch is off", func(t *testing.T) {
		_, arr, send := setup(t, false)
		send(model.ActWatched, time.Now())
		send(model.ActStop, time.Now())
		settle()
		if got := arr.writes(); len(got) != 0 {
			t.Fatalf("nothing may be deleted: %v", got)
		}
	})
	t.Run("an old play from an import", func(t *testing.T) {
		e, arr, _ := setup(t, true)
		if err := e.Ingest(ctx, model.Event{Action: model.ActWatched, Media: heat, User: "Alex", Source: manualSource, At: time.Now().Add(-48 * time.Hour)}, false); err != nil {
			t.Fatal(err)
		}
		settle()
		if got := arr.writes(); len(got) != 0 {
			t.Fatalf("left to the hourly check: %v", got)
		}
	})
	t.Run("watched, then stopped", func(t *testing.T) {
		_, arr, send := setup(t, true)
		send(model.ActWatched, time.Now())
		settle()
		if got := arr.writes(); len(got) != 0 {
			t.Fatalf("still playing (the credits), so not yet: %v", got)
		}
		send(model.ActStop, time.Now())
		deadline := time.Now().Add(5 * time.Second)
		for len(arr.writes()) < 2 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if got := arr.writes(); len(got) != 2 || got[1] != "DELETE /api/v3/moviefile/70" {
			t.Fatalf("writes once it stopped: %v", got)
		}
	})
}

func TestNewWaitMinutesDefaults(t *testing.T) {
	if (DeleteOptions{}).NewWaitMinutes() != 60 {
		t.Fatal("the wait starts at 60 minutes")
	}
	zero, two, five := 0, 2, 5
	if (DeleteOptions{WaitMinutes: &zero}).NewWaitMinutes() != 0 {
		t.Fatal("0 must stay 0: it means as soon as it's watched")
	}
	// Saved before waits were in minutes.
	if (DeleteOptions{WaitHours: &two}).NewWaitMinutes() != 120 || (DeleteOptions{WaitDays: &two}).NewWaitMinutes() != 48*60 {
		t.Fatal("a wait saved in hours or days is the same length in minutes")
	}
	if (DeleteOptions{WaitDays: &two, WaitHours: &zero, WaitMinutes: &five}).NewWaitMinutes() != 5 {
		t.Fatal("minutes win once saved")
	}
}

// Once ever, ticked DVR recordings wait 5 minutes; later changes stay.
func TestDVRMinutesOnce(t *testing.T) {
	e, _ := deleteEngine(t, "http://127.0.0.1:1")
	ctx := context.Background()
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, Shows: []string{"20"}, GraceMinutes: 60})
	e.FoldSharedWait(ctx)
	if got := e.DVRRules(ctx).GraceMinutes; got != 5 {
		t.Fatalf("ticked DVR wait after the change: %d", got)
	}
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, Shows: []string{"20"}, GraceMinutes: 30})
	e.FoldSharedWait(ctx)
	if got := e.DVRRules(ctx).GraceMinutes; got != 30 {
		t.Fatalf("the one-time change ran again: %d", got)
	}
}
