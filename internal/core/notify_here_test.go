package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const hereGrab = `{"eventType":"Grab","instanceName":"sonarr","series":{"id":1,"title":"Show"},"episodes":[{"id":1,"seasonNumber":1,"episodeNumber":2,"title":"Two"}],"release":{"releaseTitle":"Show.S01E02"}}`

// With nothing set up, notices arrive in BackTrackarr itself.
func TestNoticesArriveHereByDefault(t *testing.T) {
	e, ctx := noticeEngine(t), context.Background()
	e.notifyArr(ctx, "sonarr", []byte(hereGrab))
	e.Notify(Notice{Event: "alert", Title: "Low space"})
	e.Notify(Notice{Event: "playing", Title: "Someone pressed play"}) // not one of the usual kinds
	log := e.RecentNotices(ctx)
	if len(log) != 2 {
		t.Fatalf("%+v", log)
	}
	for _, l := range log {
		if l.Status != "sent" || l.Channel != "BackTrackarr" || len(l.Also) != 0 {
			t.Errorf("%+v", l)
		}
	}
	// What was switched off by hand before there was a choice here stays off.
	set := e.NotifySettings(ctx)
	set.Rules["alert"] = NotifyRule{}
	if set.usual("event|alert") || !set.usual("event|job_failed") {
		t.Error("a saved switch should count")
	}
}

// A kind that isn't ticked says so, and turning it back on ticks it.
func TestUntickedHereSaysWhy(t *testing.T) {
	e, ctx := noticeEngine(t), context.Background()
	if _, err := e.SaveConnection(ctx, NotifyConnection{Kind: ConnHere, On: true, Send: SendPick, Kinds: map[string]bool{"sonarr|import": true}}); err != nil {
		t.Fatal(err)
	}
	e.notifyArr(ctx, "sonarr", []byte(hereGrab))
	if l := e.RecentNotices(ctx)[0]; l.Status != "not sent" || !strings.Contains(l.Why, "isn't ticked under BackTrackarr") {
		t.Fatalf("%+v", l)
	}
	if k, _ := e.KindInfo(ctx, "sonarr|grab"); k.State() != "muted" {
		t.Fatalf("nothing gets it, so it isn't on: %+v", k)
	}
	if err := e.SetMuted(ctx, "sonarr|grab", false); err != nil {
		t.Fatal(err)
	}
	if k, _ := e.KindInfo(ctx, "sonarr|grab"); k.State() != "on" {
		t.Fatalf("%+v", k)
	}
	e.notifyArr(ctx, "sonarr", []byte(strings.ReplaceAll(hereGrab, `"episodeNumber":2`, `"episodeNumber":3`)))
	if l := e.RecentNotices(ctx)[0]; l.Status != "sent" || l.Channel != "BackTrackarr" {
		t.Fatalf("%+v", l)
	}
}

// Discord failing doesn't make a notice BackTrackarr has "not sent".
func TestDiscordIsBesideBackTrackarr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	defer srv.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })
	e, ctx := noticeEngine(t), context.Background()
	set := e.NotifySettings(ctx)
	set.Channels = []NotifyChannel{{ID: "a", Name: "general", URL: srv.URL}}
	set.Rules["alert"] = NotifyRule{On: true, Channel: "a"}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	e.Notify(Notice{Event: "alert", Title: "Low space"})
	noticeWait(t, "Discord's answer", func() bool {
		l := e.RecentNotices(ctx)[0]
		return len(l.Also) == 1 && l.Also[0].Name == "general" && l.Also[0].Status == "not sent"
	})
	if l := e.RecentNotices(ctx); len(l) != 1 || l[0].Status != "sent" || l[0].Channel != "BackTrackarr" {
		t.Fatalf("%+v", l)
	}
}

// Muting one kind leaves the rest of that app on.
func TestMutingOneKindLeavesTheRest(t *testing.T) {
	e, ctx := noticeEngine(t), context.Background()
	if err := e.SetMuted(ctx, "sonarr|import", true); err != nil {
		t.Fatal(err)
	}
	set := e.NotifySettings(ctx)
	if !set.elsewhere("sonarr|grab") || set.elsewhere("sonarr|import") {
		t.Errorf("%+v", set)
	}
}
