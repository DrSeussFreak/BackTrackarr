package core

import (
	"context"
	"strings"
	"testing"
)

// Muting a kind stops all of it except what is critical: that reaches the
// notification center, and nowhere else.
func TestCriticalGetsPastAMute(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), nil)
	if err := e.SetMuted(ctx, "event|alert", true); err != nil {
		t.Fatal(err)
	}
	e.setAlert(ctx, "frontarr", "Frontarr isn't answering.")
	if l := e.RecentNotices(ctx); len(l) != 0 {
		t.Fatalf("a muted alert was announced: %+v", l)
	}
	if a := e.Alerts(ctx); len(a) != 0 {
		t.Fatalf("a muted alert is on every page: %v", a)
	}
	e.setAlert(ctx, "backup", "The last backup failed.")
	l := e.RecentNotices(ctx)
	if len(l) != 1 || !l[0].Critical || l[0].Status != "sent" || l[0].Channel != "BackTrackarr" {
		t.Fatalf("a failed backup should get through: %+v", l)
	}
	if a := e.Alerts(ctx); len(a) != 1 || !strings.Contains(a[0], "backup") {
		t.Fatalf("on every page: %v", a)
	}
	if err := e.SetMuted(ctx, "event|alert", false); err != nil {
		t.Fatal(err)
	}
	if a := e.Alerts(ctx); len(a) != 2 {
		t.Fatalf("turned back on: %v", a)
	}

	// Paused is the same.
	if err := e.PauseKind(ctx, "event|alert", -1); err != nil {
		t.Fatal(err)
	}
	e.setAlert(ctx, "db", "The database is damaged.")
	if l := e.RecentNotices(ctx)[0]; l.Status != "sent" || !strings.Contains(l.Description, "damaged") {
		t.Fatalf("paused: %+v", l)
	}
	e.setAlert(ctx, "other", "Something small.")
	if l := e.RecentNotices(ctx)[0]; l.Status != "paused" {
		t.Fatalf("not critical, so paused: %+v", l)
	}
}

func TestAppErrorsAreCritical(t *testing.T) {
	for level, want := range map[string]bool{"warning": false, "error": true, "Error": true, "": false} {
		n, trigger, ok := arrNotice("sonarr", []byte(`{"eventType":"Health","level":"`+level+`","message":"All indexers are down"}`))
		if !ok || trigger != "health" || n.critical != want {
			t.Errorf("level %q: critical %v, trigger %q", level, n.critical, trigger)
		}
	}
}
