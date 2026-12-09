package core

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// The player app a live Plex session names is kept with the device name in
// Now Playing and in the play it records; other sources leave it blank.
func TestPlayerProductKept(t *testing.T) {
	e, st, _ := stopEngine(t)
	ctx := context.Background()
	m := model.Media{Kind: model.Episode, ShowTitle: "Show", Season: 1, Episode: 1, Title: "Pilot", DurationS: 1000, PlexKey: "10"}
	ev := model.Event{Action: model.ActStart, Media: m, User: "Alex", Owner: true, Player: "Office TV", Product: "Plezy", Source: "plex-poll"}
	if err := e.Ingest(ctx, ev, false); err != nil {
		t.Fatal(err)
	}
	row := showing(t, st)["Pilot"]
	if row.Player != "Office TV" || row.Product != "Plezy" {
		t.Fatalf("now playing: player %q product %q", row.Player, row.Product)
	}
	ev.Action, ev.Progress, ev.At = model.ActWatched, 100, time.Now()
	if err := e.Ingest(ctx, ev, false); err != nil {
		t.Fatal(err)
	}
	plays, err := st.MediaPlays(ctx, row.Media.ID, "")
	if err != nil || len(plays) != 1 || plays[0].Player != "Office TV" || plays[0].Product != "Plezy" {
		t.Fatalf("play: %+v %v", plays, err)
	}

	// A webhook play has no product.
	m2 := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, DurationS: 1000, PlexKey: "11"}
	if err := e.Ingest(ctx, model.Event{Action: model.ActWatched, Media: m2, User: "Alex", Player: "Den", Source: "plex-webhook", Progress: 100, At: time.Now()}, false); err != nil {
		t.Fatal(err)
	}
	var product string
	if err := st.DB.QueryRow(`SELECT COALESCE(p.product,'') FROM plays p JOIN media m ON m.id=p.media_id WHERE m.title='Heat'`).Scan(&product); err != nil || product != "" {
		t.Fatalf("webhook play: product %q err %v", product, err)
	}
}
