package core

import (
	"context"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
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

// An app's own errors stay muted: a download client that is away for a minute
// is an "error" to every app that uses it.
func TestAppErrorsStayMuted(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{More: config.MoreArrs{ProwlarrURL: "http://localhost:9696", ProwlarrKey: "k"}})
	if err := e.SetMuted(ctx, "app:prowlarr|health", true); err != nil {
		t.Fatal(err)
	}
	e.AppEvent(ctx, "prowlarr", []byte(`{"eventType":"Health","level":"error","message":"Can't reach the download client"}`))
	if l := e.RecentNotices(ctx); len(l) != 1 || l[0].Critical || l[0].Status != "not sent" {
		t.Fatalf("muted, but: %+v", l)
	}
}
