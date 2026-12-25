package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Audiobookshelf posts to its "Apprise API" address as {urls, title, body}.
func TestAudiobookshelfThroughApprise(t *testing.T) {
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer discord.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{Shelf: config.ShelfConfig{AudiobookshelfURL: "http://localhost:13378"}})
	found := false
	for _, a := range e.AppSenders(ctx) {
		found = found || (a.ID == "audiobookshelf" && a.Steps != "")
	}
	if !found {
		t.Fatal("Audiobookshelf should be listed once its address is set")
	}
	set := e.NotifySettings(ctx)
	set.Channels = []NotifyChannel{{ID: "c1", Name: "one", URL: discord.URL}}
	set.Arr = map[string]ArrNotify{"app:audiobookshelf": {On: true, Channel: "c1"}}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	body := `{"urls":["json://backtrackarr"],"title":"New The Daily Episode!","body":"Episode 12 has been added to The Daily podcast."}`
	if got := e.AppEvent(ctx, "audiobookshelf", []byte(body)); got != "announced" {
		t.Fatalf("audiobookshelf: %q", got)
	}
	// Seen to the end, so nothing is still being written when the test is over.
	noticeWait(t, "it to be sent", func() bool { l := e.RecentNotices(ctx); return len(l) == 1 && l[0].Status == "sent" })
	time.Sleep(30 * time.Millisecond)
}
