package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Muting, pausing or posting one of a pair silently does the same to the
// other; turning one back on turns both back on.
func TestPairedKindsChangeTogether(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{
		Arr:         []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: "http://localhost:8989", APIKey: "k"}},
		TautulliURL: "http://localhost:8181", TautulliKey: "k",
		More: config.MoreArrs{ProwlarrURL: "http://localhost:9696", ProwlarrKey: "k"},
	})
	for key, want := range map[string]string{
		"sonarr|health":       "sonarr|health_ok",
		"sonarr|health_ok":    "sonarr|health",
		"app:prowlarr|health": "app:prowlarr|health_ok",
		"app:tautulli|play":   "app:tautulli|stop",
		"app:tautulli|stop":   "app:tautulli|play",
		"sonarr|grab":         "",
		"app:tautulli|down":   "", // down and back up are one kind already
		"event|backup":        "",
		"app:tautulli|health": "", // Tautulli's "health" has no "health_ok"
		"app:plex|health":     "",
	} {
		got, _ := e.KindPartner(ctx, key)
		if got != want {
			t.Errorf("%s: partner %q, want %q", key, got, want)
		}
	}
	if k, _ := e.KindInfo(ctx, "sonarr|health"); k.PartnerLabel == "" {
		t.Fatal("the kind should name its partner, for the button")
	}

	if err := e.SetMuted(ctx, "sonarr|health_ok", true); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sonarr|health", "sonarr|health_ok"} {
		if _, muted, _ := e.MuteInfo(ctx, key); !muted {
			t.Fatalf("%s should be muted with its partner", key)
		}
	}
	if _, muted, _ := e.MuteInfo(ctx, "sonarr|grab"); muted {
		t.Fatal("muting a pair touched another kind")
	}
	if err := e.SetMuted(ctx, "sonarr|health", false); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sonarr|health", "sonarr|health_ok"} {
		if _, muted, _ := e.MuteInfo(ctx, key); muted {
			t.Fatalf("%s should be back on with its partner", key)
		}
	}

	if err := e.PauseKind(ctx, "app:prowlarr|health", time.Hour); err != nil {
		t.Fatal(err)
	}
	if !e.KindPaused(ctx, "app:prowlarr|health_ok") {
		t.Fatal("pausing one should pause its partner")
	}
	_ = e.PauseKind(ctx, "app:prowlarr|health_ok", 0)
	if e.KindPaused(ctx, "app:prowlarr|health") || e.KindPaused(ctx, "app:prowlarr|health_ok") {
		t.Fatal("ending one pause should end both")
	}
	_ = e.SetSilent(ctx, "app:tautulli|play", true)
	if k, _ := e.KindInfo(ctx, "app:tautulli|stop"); !k.Silent {
		t.Fatal("silent goes with the pair too")
	}
}

// A notice waiting its turn when its kind is muted or paused isn't sent.
func TestMutedWhileWaiting(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k"})
	n := Notice{Title: "x", mute: "app:tautulli|buffer", Channel: "c1"}
	if why := e.offSinceQueued(n); why != "" {
		t.Fatalf("on: %q", why)
	}
	_ = e.SetMuted(ctx, "app:tautulli|buffer", true)
	if why := e.offSinceQueued(n); !strings.Contains(why, "muted") {
		t.Fatalf("muted: %q", why)
	}
	_ = e.SetMuted(ctx, "app:tautulli|buffer", false)
	_ = e.PauseKind(ctx, "app:tautulli|buffer", time.Hour)
	if why := e.offSinceQueued(n); !strings.Contains(why, "paused") {
		t.Fatalf("paused: %q", why)
	}
	// BackTrackarr's own kinds that are on before anyone sets them stay on.
	if why := e.offSinceQueued(Notice{Event: "request", Title: "x"}); why != "" {
		t.Fatalf("request: %q", why)
	}
	if why := e.offSinceQueued(Notice{Event: "watched", Title: "x"}); why == "" {
		t.Fatal("watched is off until it is switched on")
	}
}
