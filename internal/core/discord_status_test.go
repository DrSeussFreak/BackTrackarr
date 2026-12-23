package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// One message for each person: put up, changed in place, taken down when
// they stop or when Frontarr goes quiet, and put up again if deleted.
func TestWatchStatus(t *testing.T) {
	var mu sync.Mutex
	msgs := map[string]string{}
	posts, edits := 0, 0
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var in struct {
			Content string
			Flags   int
		}
		json.NewDecoder(r.Body).Decode(&in)
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if r.Method == "POST" {
			if r.URL.Query().Get("wait") != "true" || in.Flags != 4096 {
				t.Error("posted without wait, or not silently")
			}
			posts++
			id = fmt.Sprint("m", posts)
			msgs[id] = in.Content
			fmt.Fprintf(w, `{"id":%q}`, id)
			return
		}
		if _, ok := msgs[id]; !ok || !strings.Contains(r.URL.Path, "/messages/") {
			w.WriteHeader(404)
			return
		}
		if r.Method == "DELETE" {
			delete(msgs, id)
			w.WriteHeader(204)
			return
		}
		edits++
		msgs[id] = in.Content
		fmt.Fprintf(w, `{"id":%q}`, id)
	}))
	defer d.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })

	e := connEngine(t)
	ctx := context.Background()
	if err := e.SetNotifySettings(ctx, NotifySettings{Channels: []NotifyChannel{{ID: "tv", Name: "#tv", URL: d.URL + "/api/webhooks/1/s"}}}); err != nil {
		t.Fatal(err)
	}
	s := WatchStatus{Channel: "tv", Who: "7", Person: "Gw*en", State: "playing", Title: "Heat (1995)", Kind: "movie", Device: "Mac", Position: 1000, Duration: 6000000}
	set := func(s WatchStatus) {
		t.Helper()
		if err := e.SetWatchStatus(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	set(s)
	if got := msgs["m1"]; !strings.HasPrefix(got, `**Gw\*en** is watching **Heat (1995)** on Mac · ends <t:`) {
		t.Fatal(got)
	}
	s.State = "paused"
	set(s)
	set(s)
	if posts != 1 || edits != 1 || !strings.Contains(msgs["m1"], "paused") {
		t.Fatal(posts, edits, msgs)
	}
	// Someone deleted it in Discord.
	delete(msgs, "m1")
	s.State = "playing"
	set(s)
	if posts != 2 || len(msgs) != 1 {
		t.Fatal(posts, msgs)
	}
	// A second person has their own, and stopping takes down only one.
	other := s
	other.Who, other.Person = "8", "Sam"
	set(other)
	s.State = "stopped"
	set(s)
	set(s)
	if len(msgs) != 1 || !strings.Contains(msgs["m3"], "Sam") {
		t.Fatal(msgs)
	}
	e.SweepWatchStatus(ctx, time.Now().Add(5*time.Minute))
	if len(msgs) != 1 {
		t.Fatal("taken down too early")
	}
	e.SweepWatchStatus(ctx, time.Now().Add(20*time.Minute))
	if len(msgs) != 0 || len(e.statuses(ctx)) != 0 {
		t.Fatal("left up:", msgs)
	}
	other.Channel = "gone"
	if err := e.SetWatchStatus(ctx, other); err != ErrNoChannel {
		t.Fatal(err)
	}
}
