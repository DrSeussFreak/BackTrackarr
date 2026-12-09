package store

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Short lists look titles up one at a time and agree with the whole-list way.
func TestWatchedFewMatchesAll(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	movie := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	ep := model.Media{Kind: model.Episode, Title: "Pilot", ShowTitle: "Best Medicine", Season: 1, Episode: 1}
	for _, m := range []*model.Media{&movie, &ep} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	st.RecordPlay(ctx, movie.ID, "sam", now.Add(-2*time.Hour), "test", "", false)
	st.RecordPlay(ctx, movie.ID, "kim", now.Add(-time.Hour), "test", "", false)
	st.RecordPlay(ctx, ep.ID, "sam", now.Add(-time.Hour), "test", "", false)
	items := []WatchItem{
		{Kind: "movie", Title: "Heat", Year: 1995},
		{Kind: "movie", Title: "Other", IMDB: "tt0113277"},
		{Kind: "movie", Title: "Unknown", Year: 2000},
		{Kind: "show", Title: "Best Medicine"},
	}
	for _, user := range []string{"", "sam", "kim"} {
		a := append([]WatchItem(nil), items...)
		b := append([]WatchItem(nil), items...)
		if err := st.fillWatchedAll(ctx, a, user); err != nil {
			t.Fatal(err)
		}
		st.fillWatchedFew(ctx, b, user)
		for i := range a {
			if a[i].MediaID != b[i].MediaID || a[i].Plays != b[i].Plays {
				t.Errorf("user %q, %s: all=%d/%d few=%d/%d", user, a[i].Title, a[i].MediaID, a[i].Plays, b[i].MediaID, b[i].Plays)
			}
		}
	}
}
