package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// The settings page shows Discord's last answer and asks again behind it.
func TestDiscordServersKept(t *testing.T) {
	var asked atomic.Int32
	var down atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/users/@me/guilds" {
			asked.Add(1)
			io.WriteString(w, `[{"id":"1","name":"Home"}]`)
			return
		}
		io.WriteString(w, `[{"id":"2","name":"tv","type":0}]`)
	}))
	defer api.Close()
	old := DiscordAPI
	DiscordAPI = api.URL
	t.Cleanup(func() { DiscordAPI = old })
	e, _ := deleteEngine(t, "http://127.0.0.1:1")
	ctx := context.Background()
	e.SetNotifySettings(ctx, NotifySettings{BotToken: "tok"})
	k := &e.notes.servers
	look := func(want int32) {
		t.Helper()
		if s, err := e.DiscordServersKept(ctx); err != nil || len(s) != 1 || asked.Load() != want {
			t.Fatalf("%+v %v, asked %d times, want %d", s, err, asked.Load(), want)
		}
	}
	idle := func() {
		t.Helper()
		for range 500 {
			k.mu.Lock()
			busy := k.asking
			k.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("still asking")
	}
	older := func(by time.Duration) { k.mu.Lock(); k.at = k.at.Add(-by); k.mu.Unlock() }
	look(1)
	look(1)
	older(time.Minute)
	if s, err := e.DiscordServersKept(ctx); err != nil || len(s) != 1 {
		t.Fatalf("%+v %v", s, err)
	}
	idle()
	look(2)
	older(time.Hour)
	look(3)
	e.SetNotifySettings(ctx, NotifySettings{BotToken: "another"})
	look(4)
	down.Store(true)
	older(time.Minute)
	_, _ = e.DiscordServersKept(ctx)
	idle()
	if _, err := e.DiscordServersKept(ctx); err == nil {
		t.Error("a problem at Discord is never shown")
	}
	e.SetNotifySettings(ctx, NotifySettings{})
	if s, err := e.DiscordServersKept(ctx); err != nil || s != nil {
		t.Errorf("no bot: %+v %v", s, err)
	}
}
