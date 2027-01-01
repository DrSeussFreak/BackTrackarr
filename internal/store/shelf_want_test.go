package store

import (
	"context"
	"testing"
	"time"
)

// A kind a page waits for is worked out, though nobody looked at it before.
func TestShelfTotalsWantedAreMade(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	slow := func() { st.shelfCost.Store(int64(statsBudget)) } // as if it had been
	ready := func(kind string) *ShelfStats {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			slow()
			if got, updating := st.ShelfStatsNow(ctx, kind); got != nil && !updating {
				return got
			}
		}
		t.Fatalf("%q never came", kind)
		return nil
	}
	for i, kind := range []string{"book", "audiobook", "audiobook"} {
		if _, err := st.DB.Exec(`INSERT INTO shelf_items(media_type,source,ext_key,title,norm_key,first_seen,updated_at) VALUES(?,'x',?,'T',?,1,1)`, kind, i, i); err != nil {
			t.Fatal(err)
		}
	}
	slow()
	if got, updating := st.ShelfStatsNow(ctx, "audiobook"); got != nil || !updating {
		t.Fatalf("waited for it: %v %v", got, updating)
	}
	if got := ready("audiobook"); got.Titles != 2 {
		t.Errorf("%d audiobooks", got.Titles)
	}
	if got := ready("book"); got.Titles != 1 {
		t.Errorf("%d books", got.Titles)
	}
	// And again after a change.
	if _, err := st.DB.Exec(`DELETE FROM shelf_items WHERE media_type='audiobook' AND ext_key='1'`); err != nil {
		t.Fatal(err)
	}
	st.shelfGen.Add(1)
	if got := ready("audiobook"); got.Titles != 1 {
		t.Errorf("%d audiobooks after one went", got.Titles)
	}
}
