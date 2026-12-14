package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// One channel that Discord keeps holding back must not delay another, a
// held-back notice is sent once Discord allows it, and the page can say
// what happened to each.
func TestSlowChannelHoldsNobodyElseUp(t *testing.T) {
	var mu sync.Mutex
	slowHits, fastGot, slowGot, slowOpen := 0, 0, 0, false
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/slow") {
			slowHits++
			if !slowOpen {
				w.WriteHeader(http.StatusTooManyRequests)
				io.WriteString(w, `{"retry_after":0.01}`)
				return
			}
			slowGot++
		} else {
			fastGot++
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discord.Close()
	old, oldBack := webhookAllowed, notifyBackoff
	webhookAllowed = func(string) bool { return true }
	notifyBackoff = []time.Duration{20 * time.Millisecond}
	t.Cleanup(func() { webhookAllowed, notifyBackoff = old, oldBack })

	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, _ := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetNotifySettings(ctx, NotifySettings{Channels: []NotifyChannel{{ID: "s", Name: "Slow", URL: discord.URL + "/slow"}, {ID: "f", Name: "Fast", URL: discord.URL + "/fast"}}})

	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			done := ok()
			mu.Unlock()
			if done {
				return
			}
		}
		t.Fatalf("never happened: %s", what)
	}
	e.Notify(Notice{Event: "arr", Title: "held back", Channel: "s", Fields: [][2]string{{"From", "sonarr"}}})
	until("the slow channel is being held back", func() bool { return slowHits >= 3 })
	e.Notify(Notice{Event: "arr", Title: "straight through", Channel: "f", Fields: [][2]string{{"From", "radarr"}}})
	until("the other channel's notice arrives meanwhile", func() bool { return fastGot == 1 && slowGot == 0 })

	// Being held back is not counted against the channel, and the notice
	// shows as waiting, not lost.
	if n := e.ChannelFailing(ctx, "s"); n != 0 {
		t.Fatalf("a rate limit is not a failure: %d", n)
	}
	status := map[string]string{}
	for _, l := range e.RecentNotices(ctx) {
		status[l.Title] = l.Status + "|" + l.Channel + "|" + l.From
	}
	if status["straight through"] != "sent|Fast|radarr" || !strings.HasPrefix(status["held back"], "waiting|Slow|sonarr") {
		t.Fatalf("log: %v", status)
	}
	// Discord lets up: the held-back notice goes, by itself.
	mu.Lock()
	slowOpen = true
	mu.Unlock()
	until("the held-back notice is sent", func() bool { return slowGot == 1 })
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if l := e.RecentNotices(ctx); l[len(l)-1].Status == "sent" {
			break
		}
	}
	if l := e.RecentNotices(ctx); l[len(l)-1].Title != "held back" || l[len(l)-1].Status != "sent" {
		t.Fatalf("log after: %+v", l)
	}
	// A notice for a channel that was removed says so instead of vanishing.
	e.Notify(Notice{Event: "arr", Title: "nowhere", Channel: "gone"})
	if l := e.RecentNotices(ctx)[0]; l.Title != "nowhere" || l.Status != "not sent" || !strings.Contains(l.Why, "no longer exists") {
		t.Fatalf("removed channel: %+v", l)
	}
}

// A paused channel is tried again by itself after a while.
func TestPausedChannelIsTriedAgain(t *testing.T) {
	var mu sync.Mutex
	status := http.StatusNotFound
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.WriteHeader(status)
	}))
	defer discord.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	e.SetNotifySettings(ctx, NotifySettings{Channels: []NotifyChannel{{ID: "c1", Name: "Media", URL: discord.URL}}, Rules: map[string]NotifyRule{"job_failed": {On: true, Channel: "c1"}}})
	e.Notify(Notice{Event: "noop"})
	n := Notice{Event: "job_failed", Title: "x", At: time.Now()}
	for i := 0; i < notifyGiveUp; i++ {
		e.deliver(ctx, n, "")
	}
	if err := e.deliver(ctx, n, ""); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("should be paused: %v", err)
	}
	// Ten minutes on, with the webhook fixed, it sends and un-pauses.
	mu.Lock()
	status = http.StatusNoContent
	mu.Unlock()
	st.SetKV(ctx, notifyProbeKey+"c1", "1")
	if err := e.deliver(ctx, n, ""); err != nil {
		t.Fatalf("the retry should have gone: %v", err)
	}
	if e.ChannelFailing(ctx, "c1") != 0 {
		t.Fatal("a success clears the pause")
	}
}
