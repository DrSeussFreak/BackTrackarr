package store

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestNamelessCopiesOfWatchesAreRemoved(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	m := model.Media{Kind: model.Episode, Title: "x", ShowTitle: "Family Guy", Season: 22, Episode: 13}
	st.UpsertMedia(ctx, &m)
	at := time.Now().Add(-time.Hour)
	st.RecordPlay(ctx, m.ID, "Scotty", at, "plex-webhook", "", false)
	st.RecordPlay(ctx, m.ID, "", at.Add(20*time.Second), "plex-mark", "", false)    // the same watch, no name
	st.RecordPlay(ctx, m.ID, "", at.Add(-30*24*time.Hour), "plex-mark", "", false) // nobody else watched then: kept
	n, err := st.DropNamelessDuplicates(ctx)
	if err != nil || n != 1 {
		t.Fatalf("removed %d, %v", n, err)
	}
	var left int
	st.DB.QueryRow(`SELECT COUNT(*) FROM plays`).Scan(&left)
	if left != 2 {
		t.Fatalf("%d plays left, want 2", left)
	}
}
