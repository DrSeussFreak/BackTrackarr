package store

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// A page never waits for a slow watched set twice: after a play arrives it
// gets the answer it had, and the fresh one is ready for the next load.
func TestSeenSetNowDoesNotMakePagesWait(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	play := func(title string) {
		t.Helper()
		m := model.Media{Kind: model.Movie, Title: title, Year: 2000}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordPlay(ctx, m.ID, "sam", time.Now(), "test", "", false); err != nil {
			t.Fatal(err)
		}
	}
	has := func(title string) bool {
		t.Helper()
		set, err := st.SeenSetNow(ctx, "sam")
		if err != nil {
			t.Fatal(err)
		}
		return set["movie|"+NormTitle(title)+"|"]
	}
	play("Heat")
	if !has("Heat") {
		t.Fatal("the first answer is built on the spot")
	}
	// A quick history is simply read again.
	play("Ronin")
	if !has("Ronin") {
		t.Fatal("a quick history should be fresh at once")
	}
	// Pretend this history is slow to read.
	st.famMu.Lock()
	c := st.seenSets["sam"]
	c.took = time.Minute
	c.at = time.Time{} // built long ago, so a rebuild may start
	st.seenSets["sam"] = c
	st.famMu.Unlock()
	play("Thief")
	if has("Thief") {
		t.Fatal("a slow history should answer with what it had, without waiting")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st.famMu.Lock()
		fresh := st.seenSets["sam"].set["movie|"+NormTitle("Thief")+"|"]
		st.famMu.Unlock()
		if fresh {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the fresh answer never arrived behind the page")
}
