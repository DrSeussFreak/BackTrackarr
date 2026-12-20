package core

import (
	"context"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func TestMuteOneKindFromTheLatestNotices(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k"})
	set := e.NotifySettings(ctx)
	set.Channels = []NotifyChannel{{ID: "c1", Name: "one", URL: "https://discord.com/api/webhooks/1/x"}}
	set.Arr = map[string]ArrNotify{"app:tautulli": {On: true, Channel: "c1"}}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	buffer := []byte(`{"bt_action":"on_buffer","user":"alice","title":"Heat"}`)
	if got := e.AppEvent(ctx, "tautulli", buffer); got != "announced" {
		t.Fatalf("buffer: %q", got)
	}
	var mute string
	for _, l := range e.RecentNotices(ctx) {
		if l.Mute != "" {
			mute = l.Mute
			break
		}
	}
	if mute != "app:tautulli|buffer" {
		t.Fatalf("the notice should know its rule, got %q", mute)
	}
	if label, muted, ok := e.MuteInfo(ctx, mute); !ok || muted || label != "Buffering" {
		t.Fatalf("before: %q %v %v", label, muted, ok)
	}
	if err := e.SetMuted(ctx, mute, true); err != nil {
		t.Fatal(err)
	}
	if got := e.AppEvent(ctx, "tautulli", buffer); got == "announced" {
		t.Fatal("muted, but still announced")
	}
	if got := e.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_error","user":"alice","title":"Heat"}`)); got != "announced" {
		t.Fatalf("muting one kind silenced another: %q", got)
	}
	// A kind that is quiet unless ticked can be turned on from here too.
	if _, muted, _ := e.MuteInfo(ctx, "app:tautulli|play"); !muted {
		t.Fatal("plays start off")
	}
	_ = e.SetMuted(ctx, "app:tautulli|play", false)
	if got := e.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_play","user":"alice","title":"Heat"}`)); got != "announced" {
		t.Fatalf("turned back on, but %q", got)
	}
	// BackTrackarr's own kinds.
	_ = e.SetMuted(ctx, "event|watched", false)
	if _, muted, ok := e.MuteInfo(ctx, "event|watched"); !ok || muted {
		t.Fatal("watched should be on")
	}
	_ = e.SetMuted(ctx, "event|watched", true)
	if _, muted, _ := e.MuteInfo(ctx, "event|watched"); !muted {
		t.Fatal("watched should be muted")
	}
	if _, _, ok := e.MuteInfo(ctx, "nonsense"); ok {
		t.Fatal("nonsense can't be muted")
	}
}
