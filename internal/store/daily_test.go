package store

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// A morning news show listed as S2026E00 is watched once a day, however many
// hours of it play; the next day's is a new watch, not a rewatch.
func TestDailyNewsCountsOnceADay(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	old := time.Local
	t.Cleanup(func() { time.Local = old })
	time.Local = time.UTC
	news := model.Media{Kind: model.Episode, Title: "WGN Morning News", ShowTitle: "WGN Morning News", Season: 2026, Episode: 0}
	if err := st.UpsertMedia(ctx, &news); err != nil {
		t.Fatal(err)
	}
	show := model.Media{Kind: model.Episode, Title: "Pilot", ShowTitle: "Andor", Season: 1, Episode: 1}
	st.UpsertMedia(ctx, &show)
	day := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	played := func(m model.Media, at time.Time) bool {
		t.Helper()
		ok, err := st.RecordPlay(ctx, m.ID, "gwen", at, "test", "", false)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !played(news, day.Add(5*time.Hour)) {
		t.Fatal("the first watch of the day counts")
	}
	if played(news, day.Add(9*time.Hour)) || played(news, day.Add(23*time.Hour)) {
		t.Fatal("later sittings the same day are the same watch")
	}
	if !played(news, day.Add(29*time.Hour)) {
		t.Fatal("the next day's broadcast is a new watch")
	}
	// An ordinary episode keeps the usual three-hour window.
	if !played(show, day.Add(5*time.Hour)) || !played(show, day.Add(9*time.Hour)) {
		t.Fatal("an ordinary episode watched twice in a day is two watches")
	}
	stats, err := st.Stats(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range stats.Rewatched {
		if r.Name == "WGN Morning News · S2026E00" {
			t.Fatal("a daily show is not a rewatch")
		}
	}
}
