package core

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// A page of notices reads the settings once, however many notices it has, and
// shows the same as asking afresh for each.
func TestNoticePageReadsSettingsOnce(t *testing.T) {
	ctx := context.Background()
	eng, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://127.0.0.1:1", TautulliKey: "k"})
	set := eng.NotifySettings(ctx)
	set.Arr = map[string]ArrNotify{"app:tautulli": {On: true}}
	set.Muted = map[string]bool{"app:tautulli|buffer": true}
	if err := eng.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if err := eng.PauseKind(ctx, "app:tautulli|stop", time.Hour); err != nil {
		t.Fatal(err)
	}
	keys := []string{"app:tautulli|buffer", "app:tautulli|stop", "event|deleted", "app:gone|other"}
	look := eng.NoticeLook(ctx)
	for _, k := range keys {
		a, aok := eng.KindInfo(ctx, k)
		b, bok := eng.KindInfo(look, k)
		if aok != bok || !reflect.DeepEqual(a, b) {
			t.Errorf("%s: %+v, but %+v on a page", k, a, b)
		}
	}
	start := time.Now()
	for i := range 200 {
		eng.KindInfo(ctx, keys[i%2])
	}
	each := time.Since(start)
	start = time.Now()
	for i := range 200 {
		eng.KindInfo(look, keys[i%2])
	}
	t.Logf("200 notices: %v reading each time, %v reading once", each, time.Since(start))

	// A change made since isn't read again by the same page, but is by the next.
	set.Muted = nil
	if err := eng.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if k, _ := eng.KindInfo(look, keys[0]); !k.Muted {
		t.Error("the settings were read a second time for one page")
	}
	if k, _ := eng.KindInfo(eng.NoticeLook(ctx), keys[0]); k.Muted {
		t.Error("the next page doesn't see the change")
	}
}
