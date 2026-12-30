package core

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Every notice has a kind that can be muted, and turned back on.
func TestEveryNoticeCanBeMuted(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k"})
	set := e.NotifySettings(ctx)
	set.Channels = []NotifyChannel{{ID: "c1", Name: "one", URL: "http://localhost:1/x"}}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	send := map[string]func(){
		"app:tautulli|empty":   func() { e.AppEvent(ctx, "tautulli", []byte(`{}`)) },
		"app:other|empty":      func() { e.AppEvent(ctx, "something", []byte(`{"a":1}`)) },
		"app:other|other":      func() { e.AppEvent(ctx, "something", []byte(`{"title":"Hi"}`)) },
		"app:frontarr|message": func() { e.Notify(Notice{Event: "frontarr", From: "Frontarr", Channel: "c1", Title: "Hello"}) },
		"app:gone|health":      func() { e.logNotice(ctx, Notice{Title: "Old app", mute: "app:gone|health"}, "", "not sent", "x") },
		"event|update_ready":   func() { e.Notify(Notice{Event: "update_ready", Title: "An update"}) },
		"app:tautulli|upgrade": func() { e.logNotice(ctx, Notice{Title: "Odd one", mute: "app:tautulli|upgrade"}, "", "not sent", "y") },
	}
	listed := func(key string) (KindState, bool) {
		for _, g := range e.NoticeKinds(ctx) {
			for _, k := range g.Kinds {
				if k.Key == key {
					return k, true
				}
			}
		}
		return KindState{}, false
	}
	for key, f := range send {
		f()
		l := e.RecentNotices(ctx)[0]
		if l.Mute != key {
			t.Errorf("%s: %q has the kind %q", key, l.Title, l.Mute)
			continue
		}
		if err := e.SetMuted(ctx, key, true); err != nil {
			t.Errorf("%s can't be muted: %v", key, err)
		}
		if k, ok := listed(key); !ok || !k.Muted || k.App == "" || k.Label == "" {
			t.Errorf("%s: muted, but Notices by app has %+v, %v", key, k, ok)
		}
		if err := e.SetMuted(ctx, key, false); err != nil || e.KindMuted(ctx, key) {
			t.Errorf("%s doesn't turn back on: %v", key, err)
		}
	}
	for _, l := range e.RecentNotices(ctx) {
		if _, ok := e.KindInfo(ctx, l.Mute); !ok {
			t.Errorf("%q has no kind to mute", l.Title)
		}
	}

	// Muted, Frontarr's message isn't sent.
	_ = e.SetMuted(ctx, frontarrKind, true)
	send[frontarrKind]()
	if l := e.RecentNotices(ctx)[0]; l.Status != "not sent" || l.Mute != frontarrKind {
		t.Errorf("Frontarr, muted: %+v", l)
	}
	// Paused, an empty message is marked so.
	if err := e.PauseKind(ctx, "app:tautulli|empty", time.Hour); err != nil {
		t.Fatal(err)
	}
	send["app:tautulli|empty"]()
	if l := e.RecentNotices(ctx)[0]; l.Status != "paused" {
		t.Errorf("empty, paused: %+v", l)
	}
}

// Notices kept from before get their kind too.
func TestOldNoticesGetAKind(t *testing.T) {
	senders := []AppSender{{ID: "tautulli", Name: "Tautulli"}}
	for _, c := range []struct {
		l    NoticeLog
		want string
	}{
		{NoticeLog{Title: tautulliEmptyTitle, From: "Tautulli"}, "app:tautulli|empty"},
		{NoticeLog{Title: emptyTitle, From: "gone"}, "app:other|empty"},
		{NoticeLog{Title: "Hello", From: "Frontarr"}, frontarrKind},
		{NoticeLog{Title: "x", Mute: "event|alert"}, "event|alert"},
	} {
		if got := oldKind(c.l, senders); got != c.want {
			t.Errorf("%+v: %q, want %q", c.l, got, c.want)
		}
	}
}
