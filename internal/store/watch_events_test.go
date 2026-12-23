package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A change from Frontarr counts once, and the newest change to a title wins.
func TestApplyWatchEvent(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Now().Unix()
	heat := WatchItem{Kind: "movie", Title: "Heat", Year: 1995}
	on := func() int {
		items, err := st.WatchItemsPlain(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	if ch, err := st.ApplyWatchEvent(ctx, 0, "add", heat, now-100); err != nil || !ch || on() != 1 {
		t.Fatalf("add: %v %v %d", ch, err, on())
	}
	if ch, _ := st.ApplyWatchEvent(ctx, 0, "add", heat, now-100); ch || on() != 1 {
		t.Fatal("the same add twice changed something")
	}
	// Removed there before it was added here again: the add here stays.
	if _, _, err := st.AddWatchItem(ctx, WatchItem{Kind: "movie", Title: "Ronin", Year: 1998, AddedAt: now - 10}); err != nil {
		t.Fatal(err)
	}
	if ch, _ := st.ApplyWatchEvent(ctx, 0, "remove", WatchItem{Kind: "movie", Title: "Ronin", Year: 1998}, now-50); ch || on() != 2 {
		t.Fatal("an older removal took off a newer add")
	}
	if ch, err := st.ApplyWatchEvent(ctx, 0, "remove", heat, now-40); err != nil || !ch || on() != 1 {
		t.Fatalf("remove: %v %v", ch, err)
	}
	// An add older than that removal doesn't bring it back; a newer one does.
	if ch, err := st.ApplyWatchEvent(ctx, 0, "add", heat, now-60); ch || !errors.Is(err, ErrNewerHere) || on() != 1 {
		t.Fatal("an older add undid a newer removal")
	}
	if ch, _ := st.ApplyWatchEvent(ctx, 0, "add", heat, now-5); !ch || on() != 2 {
		t.Fatal("a newer add didn't bring it back")
	}
	if _, err := st.ApplyWatchEvent(ctx, 99, "add", heat, now); !errors.Is(err, ErrNoWatchList) {
		t.Fatalf("a missing list: %v", err)
	}
}
