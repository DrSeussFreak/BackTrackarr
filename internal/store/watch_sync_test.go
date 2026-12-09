package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// After titles from an import are taken off and their list deleted, leftover
// duplicate records don't bring the list back, and each record is read once.
func TestWatchImportSyncKeepsRemovedOff(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	for i := 0; i < 40; i++ {
		for _, at := range []string{"a", "b"} { // the same title twice, as some exports hold it
			raw := fmt.Sprintf(`{"list":"Old List","item":{"listed_at":"%s","movie":{"title":"Film %d","year":2001}}}`, at, i)
			if _, err := st.SaveImportExtra(ctx, "trakt-import", "list", "Film", []byte(raw)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n, err := st.SyncWatchImports(ctx); err != nil || n != 40 {
		t.Fatalf("first sync added %d, %v; want 40", n, err)
	}
	if n, err := st.MoveImportedWatchToIgnored(ctx, "trakt", []string{"sam"}); err != nil || n != 40 {
		t.Fatalf("moved %d, %v", n, err)
	}
	// A new record from elsewhere makes the next sync run again.
	if _, err := st.SaveImportExtra(ctx, "plex-import", "list", "x", []byte(`{"list":"Plex picks","item":{"movie":{"title":"New One","year":2020}}}`)); err != nil {
		t.Fatal(err)
	}
	if n, err := st.SyncWatchImports(ctx); err != nil || n != 1 {
		t.Fatalf("second sync added %d, %v; want only the new Plex title", n, err)
	}
	lists, _ := st.WatchLists(ctx)
	for _, l := range lists {
		if l.Name == "Old List" {
			t.Fatalf("the deleted list came back: %+v", lists)
		}
	}
	var left int
	st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM import_extras e WHERE NOT EXISTS (SELECT 1 FROM watch_items w WHERE w.ext_hash=e.hash)
		AND NOT EXISTS (SELECT 1 FROM watch_import_seen d WHERE d.hash=e.hash)`).Scan(&left)
	if left != 0 {
		t.Fatalf("%d records would be read again on every sync", left)
	}
	// Taking a title off a list that still exists doesn't stop it coming back
	// to that list from a later record.
	id, _ := st.CreateWatchList(ctx, "Plex picks", "plex")
	items, _ := st.WatchItems(ctx, id, "")
	if len(items) != 1 {
		t.Fatalf("Plex picks holds %d", len(items))
	}
}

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
