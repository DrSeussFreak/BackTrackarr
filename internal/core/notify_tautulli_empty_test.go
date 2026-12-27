package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// A Tautulli message that arrives with no body still says what happened:
// from the header Connect it adds, or, with none, in words that say why.
func TestTautulliEmptyMessage(t *testing.T) {
	ctx := context.Background()
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer discord.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k"})
	set := e.NotifySettings(ctx)
	set.Channels = []NotifyChannel{{ID: "c1", Name: "one", URL: discord.URL + "/x"}}
	set.Arr = map[string]ArrNotify{"app:tautulli": {On: true, Channel: "c1"}}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if got := e.AppEventAs(ctx, "tautulli", nil, "on_intdown"); got != "announced" {
		t.Fatalf("empty with a header: %q", got)
	}
	if l := e.RecentNotices(ctx)[0]; l.Title != "The Plex server isn't answering" || l.Mute != "app:tautulli|down" {
		t.Fatalf("logged: %+v", l)
	}
	if got := e.AppEventAs(ctx, "tautulli", []byte("null"), "on_buffer"); got != "announced" {
		t.Fatalf("null with a header: %q", got)
	}
	if l := e.RecentNotices(ctx)[0]; l.Title != "Someone keeps buffering on something" || l.Description == "" {
		t.Fatalf("no details still reads: %+v", l)
	}
	// No header either: logged with a title and a reason, never blank.
	if got := e.AppEventAs(ctx, "tautulli", []byte(" "), ""); !strings.Contains(got, "Connect it") {
		t.Fatalf("empty: %q", got)
	}
	l := e.RecentNotices(ctx)[0]
	waitSent(e)
	if !strings.Contains(l.Title, "nothing in it") || !strings.Contains(l.Why, "Test button") {
		t.Fatalf("empty logged as: %+v", l)
	}
}

// A trigger outside the usual list still reads as what it is.
func TestTautulliOtherTriggers(t *testing.T) {
	n, trig, ok := tautulliNotice([]byte(`{"bt_action":"on_credits","user":"alice","title":"Heat"}`))
	if !ok || trig != "other" || n.Title != "alice reached the credits of Heat" {
		t.Fatalf("credits: %v %q %q", ok, trig, n.Title)
	}
	n, trig, ok = tautulliNotice([]byte(`{"bt_action":"on_something_new"}`))
	if !ok || trig != "other" || n.Title != "Tautulli: something new" {
		t.Fatalf("unknown: %v %q %q", ok, trig, n.Title)
	}
	for _, h := range []string{tautulliHeaders("on_intro")} {
		if !strings.Contains(h, TautulliActionHeader) {
			t.Fatal(h)
		}
	}
}

// A message from an app switched off on Notifications isn't sent, but it is
// written down with the reason, so it doesn't vanish without a trace.
func TestSwitchedOffAppIsLogged(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k"})
	set := e.NotifySettings(ctx)
	set.Arr = map[string]ArrNotify{"app:tautulli": {On: false, Channel: "c1"}}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if got := e.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_buffer","user":"alice","title":"Heat"}`)); got == "announced" {
		t.Fatal("an app that's off announced")
	}
	l := e.RecentNotices(ctx)[0]
	if l.Status != "not sent" || l.Why != "\"Buffering\" isn't ticked under BackTrackarr on Notifications" || l.Title != "alice keeps buffering on Heat" || l.Mute != "app:tautulli|buffer" {
		t.Fatalf("logged as %+v", l)
	}
}
