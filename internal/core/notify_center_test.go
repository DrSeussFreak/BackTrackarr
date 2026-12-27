package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// A kind paused for now is listed as paused and not sent, and comes back by
// itself when its time is up. Silent kinds go to Discord without a ping,
// and every post links to the notice's own page.
func TestPauseSilentAndNoticePage(t *testing.T) {
	var mu sync.Mutex
	var posts []map[string]any
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		posts = append(posts, m)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discord.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })

	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k", BaseURL: "https://bt.example.com"})
	set := e.NotifySettings(ctx)
	set.Channels = []NotifyChannel{{ID: "c1", Name: "one", URL: discord.URL}}
	set.Arr = map[string]ArrNotify{"app:tautulli": {On: true, Channel: "c1"}}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	const kind = "app:tautulli|buffer"
	buffer := func(title string) {
		e.AppEvent(ctx, "tautulli", []byte(`{"bt_action":"on_buffer","user":"alice","title":"`+title+`"}`))
	}
	latest := func() NoticeLog { return e.RecentNotices(ctx)[0] }
	waitPosts := func(n int) []map[string]any {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			if len(posts) >= n {
				p := append([]map[string]any(nil), posts...)
				mu.Unlock()
				return p
			}
			mu.Unlock()
		}
		t.Fatalf("expected %d posts", n)
		return nil
	}

	if err := e.PauseKind(ctx, kind, time.Hour); err != nil {
		t.Fatal(err)
	}
	if k, _ := e.KindInfo(ctx, kind); !k.Paused || k.Until == 0 || k.State() != "paused" || k.App != "Tautulli" {
		t.Fatalf("paused for an hour: %+v", k)
	}
	buffer("Heat")
	if l := latest(); l.Status != "paused" || !strings.Contains(l.Why, "Paused until") || l.Mute != kind {
		t.Fatalf("a paused kind is listed as paused: %+v", l)
	}
	// Its time runs out: it is on again without anyone pressing anything.
	b, _ := json.Marshal(map[string]KindQuiet{kind: {Until: time.Now().Add(-time.Second).Unix()}})
	_ = e.st.SetKV(ctx, noticeQuietKey, string(b))
	if e.KindPaused(ctx, kind) {
		t.Fatal("the pause should have ended by itself")
	}
	buffer("Ronin")
	p := waitPosts(1)
	if _, silent := p[0]["flags"]; silent {
		t.Fatal("not silent")
	}
	embed := p[0]["embeds"].([]any)[0].(map[string]any)
	id := latest().ID
	page := "https://bt.example.com/notices/" + noticeIDText(id)
	if !strings.Contains(jsonText(embed), page) {
		t.Fatalf("the post should link to %s: %v", page, embed)
	}
	if l, ok := e.NoticeByID(ctx, id); !ok || l.Title == "" || len(l.Fields) == 0 {
		t.Fatalf("the notice keeps what it said: %+v", l)
	}

	// Silent: posted, with Discord's no-ping flag.
	if err := e.SetSilent(ctx, kind, true); err != nil {
		t.Fatal(err)
	}
	buffer("Thief")
	p = waitPosts(2)
	if f, _ := p[1]["flags"].(float64); f != 4096 {
		t.Fatalf("silent posts carry flags 4096: %v", p[1])
	}
	if k, _ := e.KindInfo(ctx, kind); k.State() != "silent" {
		t.Fatalf("state: %s", k.State())
	}
	// Until turned back on.
	_ = e.PauseKind(ctx, kind, -1)
	if k, _ := e.KindInfo(ctx, kind); !k.Paused || k.Until != 0 {
		t.Fatalf("paused for good: %+v", k)
	}
	_ = e.PauseKind(ctx, kind, 0)
	if e.KindPaused(ctx, kind) {
		t.Fatal("resumed")
	}
	if err := e.PauseKind(ctx, "nonsense|x", time.Hour); err == nil {
		t.Fatal("unknown kinds can't be paused")
	}

	// Dismiss and undo.
	if got := e.DismissNotices(ctx, true, 0, id); len(got) != 1 {
		t.Fatal(got)
	}
	if l, _ := e.NoticeByID(ctx, id); !l.Dismissed {
		t.Fatal("dismissed")
	}
	e.DismissNotices(ctx, false, 0, id)
	if l, _ := e.NoticeByID(ctx, id); l.Dismissed {
		t.Fatal("undone")
	}
}

// Every app's kinds are listed in its own words, BackTrackarr's own first.
func TestNoticeKindsPerApp(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{TautulliURL: "http://localhost:8181", TautulliKey: "k"})
	apps := e.NoticeKinds(ctx)
	if len(apps) < 2 || apps[0].App != "BackTrackarr" {
		t.Fatalf("%+v", apps)
	}
	found := false
	for _, a := range apps {
		if a.App == "Tautulli" {
			for _, k := range a.Kinds {
				if k.Key == "app:tautulli|buffer" && k.Label == "Buffering" && k.State() == "on" && !k.AppOff {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("Tautulli's Buffering should be listed: %+v", apps)
	}
}

func noticeIDText(n int64) string { b, _ := json.Marshal(n); return string(b) }
func jsonText(v any) string       { b, _ := json.Marshal(v); return string(b) }
