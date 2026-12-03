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

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestDiscordNotifications(t *testing.T) {
	var mu sync.Mutex
	var got []map[string]any
	status := http.StatusNoContent
	hits := 0
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		hits++
		if hits == 1 { // Discord's rate limit, once
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"retry_after":0.05}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if status < 300 {
			got = append(got, body)
		}
		w.WriteHeader(status)
	}))
	defer discord.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })

	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, _ := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetNotifySettings(ctx, NotifySettings{Channels: []NotifyChannel{{ID: "c1", Name: "Media", URL: discord.URL}},
		Rules: map[string]NotifyRule{"watched": {On: true, Channel: "c1", Mention: "123456789012", People: []string{"Gwen"}}, "job_failed": {On: true, Channel: "c1"}}})
	wait := func(n int) []map[string]any {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			if len(got) >= n {
				out := append([]map[string]any(nil), got...)
				mu.Unlock()
				return out
			}
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), got...)
	}
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	watch := func(user, source string, private bool) {
		if err := e.Ingest(ctx, model.Event{Action: model.ActWatched, Media: heat, User: user, Source: source, Player: "TV", Private: private, At: time.Now()}, false); err != nil {
			t.Fatal(err)
		}
	}
	watch("Alex", "plex", false)            // not someone the rule is for
	watch("Gwen", "tautulli-import", false) // an import
	watch("Gwen", "plex", true)             // private library
	heat.Title, heat.Year = "Ronin", 1998
	watch("Gwen", "plex", false) // this one
	msgs := wait(1)
	time.Sleep(200 * time.Millisecond)
	msgs = wait(1)
	if len(msgs) != 1 {
		t.Fatalf("want exactly one notice, got %d: %+v", len(msgs), msgs)
	}
	embed := msgs[0]["embeds"].([]any)[0].(map[string]any)
	if embed["title"] != "Ronin (1998)" || msgs[0]["content"] != "<@&123456789012>" {
		t.Fatalf("message: %+v", msgs[0])
	}
	// A failed job is announced; a second identical one within ten minutes isn't.
	e.Jobs.Start(ctx, "archive ← plex", func(context.Context, func(string)) error { return io.ErrUnexpectedEOF })
	if msgs = wait(2); len(msgs) != 2 || !strings.Contains(msgs[1]["embeds"].([]any)[0].(map[string]any)["title"].(string), "archive ← plex failed") {
		t.Fatalf("job failure: %+v", msgs)
	}
	// Six refusals in a row pause the channel and raise an alert.
	mu.Lock()
	status = http.StatusNotFound
	mu.Unlock()
	for i := 0; i < notifyGiveUp; i++ {
		e.deliver(ctx, Notice{Event: "job_failed", Title: "x"}, "")
	}
	if e.ChannelFailing(ctx, "c1") < notifyGiveUp || len(e.Alerts(ctx)) == 0 {
		t.Fatalf("a failing channel should pause and say so: %d %v", e.ChannelFailing(ctx, "c1"), e.Alerts(ctx))
	}
	if err := e.deliver(ctx, Notice{Event: "job_failed", Title: "x"}, ""); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("paused channel: %v", err)
	}
}

func TestOnlyDiscordWebhooksAreAccepted(t *testing.T) {
	for u, ok := range map[string]bool{
		"https://discord.com/api/webhooks/123456/abc_DEF-ghi":        true,
		"https://canary.discord.com/api/webhooks/123/x":              true,
		"https://discordapp.com/api/webhooks/1/y":                    true,
		"http://discord.com/api/webhooks/1/y":                        false,
		"https://example.com/api/webhooks/1/y":                       false,
		"https://discord.com.evil.example/api/webhooks/1/y":          false,
		"https://discord.com/api/webhooks/1/y?wait=true&x=@everyone": false,
	} {
		if ValidWebhook(u) != ok {
			t.Errorf("%s: %v", u, !ok)
		}
	}
	if mentionText("@here") != "@here" || mentionText("987654321098") != "<@&987654321098>" || mentionText("hello") != "" {
		t.Error("mentions")
	}
}
