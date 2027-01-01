package core

import (
	"context"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Recordings Frontarr saw end are announced here, unless nothing would.
func TestTakeRecording(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{})
	// Someone who picked kinds before these two existed gets them ticked, once.
	here := func(on bool, kinds map[string]bool) NotifySettings {
		return NotifySettings{Connections: []NotifyConnection{{ID: ConnHere, Kind: ConnHere, Name: "BackTrackarr", On: on, Send: SendPick, Kinds: kinds}}}
	}
	if err := e.SetNotifySettings(ctx, here(true, map[string]bool{"event|alert": true})); err != nil {
		t.Fatal(err)
	}
	n := Notice{Event: "record_failed", Title: "Recording failed", Description: "News"}
	if !e.TakeRecording(ctx, n) {
		t.Fatal("not taken")
	}
	if l := e.RecentNotices(ctx); len(l) != 1 || l[0].Status != "sent" || l[0].Mute != "event|record_failed" {
		t.Fatalf("%+v", l)
	}
	// Muted: taken, and nobody hears of it.
	if err := e.SetMuted(ctx, "event|record_failed", true); err != nil {
		t.Fatal(err)
	}
	n.Description = "Other"
	if !e.TakeRecording(ctx, n) || len(e.RecentNotices(ctx)) != 1 {
		t.Fatalf("muted: %+v", e.RecentNotices(ctx))
	}
	// Unticked since: stays so.
	set := e.NotifySettings(ctx)
	set.Connections[len(set.Connections)-1].Kinds = map[string]bool{"event|alert": true}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if k := e.NotifySettings(ctx).Connections; k[len(k)-1].Kinds["event|recorded"] {
		t.Fatal("ticked again")
	}
	// Everything off: Frontarr keeps telling it.
	set = here(false, nil)
	set.RecordKinds = true
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if s := e.NotifySettings(ctx); e.TakeRecording(ctx, n) || s.Notifies() {
		t.Fatal("nothing is on")
	}
}
