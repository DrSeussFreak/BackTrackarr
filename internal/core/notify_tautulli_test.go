package core

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// fakeTautulli stands in for Tautulli's API.
type fakeTautulli struct {
	notifiers []map[string]any
	sets      []url.Values
}

func (f *fakeTautulli) call(_ context.Context, _ string, form url.Values, out any) error {
	switch form.Get("cmd") {
	case "get_notifiers":
		b, _ := json.Marshal(f.notifiers)
		return json.Unmarshal(b, out)
	case "add_notifier_config":
		f.notifiers = append(f.notifiers, map[string]any{"id": 10 + len(f.notifiers), "agent_name": "webhook", "friendly_name": ""})
	case "set_notifier_config":
		f.sets = append(f.sets, form)
		for _, n := range f.notifiers {
			if form.Get("notifier_id") == tautNum(n["id"]) {
				n["friendly_name"] = form.Get("friendly_name")
			}
		}
	}
	return nil
}

func tautNum(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestConnectTautulli(t *testing.T) {
	ctx := context.Background()
	f := &fakeTautulli{notifiers: []map[string]any{{"id": 3, "agent_name": "discord", "friendly_name": "mine"}, {"id": 4, "agent_name": "webhook", "friendly_name": "someone else's"}}}
	old := tautulliCall
	tautulliCall = f.call
	defer func() { tautulliCall = old }()

	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{})
	if err := e.ConnectTautulli(ctx, "http://localhost:8787/webhook/app/tautulli/tok"); err == nil {
		t.Fatal("no address or key: should be refused")
	}
	e, _, _ = testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k"})
	if err := e.ConnectTautulli(ctx, "http://localhost:8787/webhook/app/tautulli/tok"); err != nil {
		t.Fatal(err)
	}
	// One new webhook agent was added; the two that were there are untouched.
	if len(f.notifiers) != 3 || f.notifiers[1]["friendly_name"] != "someone else's" || f.notifiers[2]["friendly_name"] != "BackTrackarr" {
		t.Fatalf("notifiers: %+v", f.notifiers)
	}
	set := f.sets[0]
	if set.Get("webhook_hook") != "http://localhost:8787/webhook/app/tautulli/tok" || set.Get("webhook_method") != "POST" || set.Get("on_play") != "1" || set.Get("on_intdown") != "1" {
		t.Fatalf("set: %v", set)
	}
	// Every body is JSON that names its own trigger, and so is every header.
	for action := range tautulliActions {
		var h map[string]string
		if err := json.Unmarshal([]byte(set.Get(action+"_subject")), &h); err != nil || h[TautulliActionHeader] != action {
			t.Fatalf("%s headers: %q %v", action, set.Get(action+"_subject"), err)
		}
		var b map[string]string
		if err := json.Unmarshal([]byte(set.Get(action+"_body")), &b); err != nil || b["bt_action"] != action || b["user"] != "{user}" {
			t.Fatalf("%s body: %q %v", action, set.Get(action+"_body"), err)
		}
	}
	// Intros, credits and ad breaks get words, but are left as they were.
	if set.Get("on_intro") != "" || !strings.Contains(set.Get("on_intro_body"), "on_intro") {
		t.Fatalf("intro: %q %q", set.Get("on_intro"), set.Get("on_intro_body"))
	}
	// A second press updates the same agent instead of adding another.
	if err := e.ConnectTautulli(ctx, "http://localhost:8787/webhook/app/tautulli/tok2"); err != nil {
		t.Fatal(err)
	}
	if len(f.notifiers) != 3 || len(f.sets) != 2 || f.sets[1].Get("notifier_id") != f.sets[0].Get("notifier_id") || f.sets[1].Get("webhook_hook") != "http://localhost:8787/webhook/app/tautulli/tok2" {
		t.Fatalf("second press: %+v %v", f.notifiers, f.sets[1])
	}
}

func TestTautulliNotice(t *testing.T) {
	msg := func(m map[string]string) []byte { b, _ := json.Marshal(m); return b }
	n, trig, ok := tautulliNotice(msg(map[string]string{"bt_action": "on_buffer", "user": "alice", "title": "Andor - Two", "show": "Andor", "season": "01", "episode": "02", "episode_name": "Two", "player": "Living Room", "product": "Plex for LG", "server": "Home"}))
	if !ok || trig != "buffer" || n.Title != "alice keeps buffering on Andor S01E02, Two" {
		t.Fatalf("buffer: %q %q %v", trig, n.Title, ok)
	}
	if got := n.Fields; len(got) != 3 || got[1] != [2]string{"Player", "Living Room Plex for LG"} {
		t.Fatalf("fields: %v", got)
	}
	n, trig, _ = tautulliNotice(msg(map[string]string{"bt_action": "on_play", "user": "bob", "title": "Heat", "year": "1995", "media_type": "movie"}))
	if trig != "play" || n.Title != "bob started Heat (1995)" {
		t.Fatalf("play: %q %q", trig, n.Title)
	}
	n, trig, _ = tautulliNotice(msg(map[string]string{"bt_action": "on_intdown", "server": "Home"}))
	if trig != "down" || n.Title != "The Plex server isn't answering" || len(n.Fields) != 2 {
		t.Fatalf("down: %q %q %v", trig, n.Title, n.Fields)
	}
	for _, body := range []string{``, `{}`, `null`, `{"title":"x"}`, `not json`} {
		if _, _, ok := tautulliNotice([]byte(body)); ok {
			t.Errorf("%q should not read as one of ours", body)
		}
	}
}

func TestTautulliEventsAndQuietOnes(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k", More: config.MoreArrs{SabnzbdURL: "http://localhost:8080"}})
	set := e.NotifySettings(ctx)
	set.Channels = []NotifyChannel{{ID: "c1", Name: "one", URL: "https://discord.com/api/webhooks/1/x"}}
	set.Arr = map[string]ArrNotify{"app:tautulli": {On: true, Channel: "c1"}, "app:sabnzbd": {On: true, Channel: "c1"}}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	// An empty message says what to do about it, instead of nothing.
	if got := e.AppEvent(ctx, "tautulli", []byte(``)); !strings.Contains(got, "Connect it") {
		t.Fatalf("empty: %q", got)
	}
	if got := e.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_buffer","user":"alice","title":"Heat"}`)); got != "announced" {
		t.Fatalf("buffer: %q", got)
	}
	// Plays are off until ticked.
	if got := e.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_play","user":"alice","title":"Heat"}`)); !strings.Contains(got, "off") {
		t.Fatalf("play should be quiet: %q", got)
	}
	set = e.NotifySettings(ctx)
	r := set.Arr["app:tautulli"]
	r.Triggers = map[string]ArrTriggerRule{"play": {}}
	set.Arr["app:tautulli"] = r
	e.SetNotifySettings(ctx, set)
	if got := e.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_play","user":"alice","title":"Heat"}`)); got != "announced" {
		t.Fatalf("play once ticked: %q", got)
	}
	// A hand-written Tautulli body still works as a plain message.
	if got := e.AppEvent(ctx, "tautulli", []byte(`{"title":"Hello","message":"there"}`)); got != "announced" {
		t.Fatalf("hand-written: %q", got)
	}
	// SABnzbd has its own row and reads Apprise's JSON.
	found := false
	for _, a := range e.AppSenders(ctx) {
		found = found || (a.ID == "sabnzbd" && a.Scheme == "json")
	}
	if !found {
		t.Fatal("SABnzbd should be listed once its address is set")
	}
	if got := e.AppEvent(ctx, "sabnzbd", []byte(`{"version":"1.0","title":"SABnzbd: Job finished","message":"Heat.1995 completed","type":"success"}`)); got != "announced" {
		t.Fatalf("sabnzbd: %q", got)
	}
}
