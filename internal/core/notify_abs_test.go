package core

import (
	"context"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Audiobookshelf posts to its "Apprise API" address as {urls, title, body}.
func TestAudiobookshelfThroughApprise(t *testing.T) {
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
	set.Channels = []NotifyChannel{{ID: "c1", Name: "one", URL: "https://discord.com/api/webhooks/1/x"}}
	set.Arr = map[string]ArrNotify{"app:audiobookshelf": {On: true, Channel: "c1"}}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	body := `{"urls":["json://backtrackarr"],"title":"New The Daily Episode!","body":"Episode 12 has been added to The Daily podcast."}`
	if got := e.AppEvent(ctx, "audiobookshelf", []byte(body)); got != "announced" {
		t.Fatalf("audiobookshelf: %q", got)
	}
}
