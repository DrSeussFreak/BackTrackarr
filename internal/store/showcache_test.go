package store

import (
	"context"
	"testing"
	"time"
)

// The page keeps showing the last recorded-shows list after the archive runs,
// and a fresh one is worked out behind it. Deleting always gets a fresh list.
func TestShowNamesForPageNeverWaitsAgain(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	key := "DVR"
	showNamesCache.mu.Lock()
	showNamesCache.of, showNamesCache.m = st, map[string]cachedShowNames{key: {at: time.Now(), shows: []PlexEntry{{RatingKey: "1", Title: "Old"}}}}
	showNamesCache.mu.Unlock()
	ForgetPlexShows()
	got, _ := st.PlexShowNamesForPage(ctx, []string{"DVR"})
	if len(got) != 1 || got[0].Title != "Old" {
		t.Fatalf("the page waited instead of showing the last list: %+v", got)
	}
	fresh, _ := st.PlexShowNamesIn(ctx, []string{"DVR"})
	for _, sh := range fresh {
		if sh.Title == "Old" {
			t.Fatalf("deleting was given the stale list: %+v", fresh)
		}
	}
	for i := 0; i < 100; i++ { // let the background refresh finish before the store closes
		showNamesCache.mu.Lock()
		n := len(showNamesCache.busy)
		showNamesCache.mu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}
